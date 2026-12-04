package main

// Several stations on one network interface: one reader of the interface hands each station the
// frames for its own MAC address (and every station the multicast and broadcast frames), each
// station sends through the interface with its own address. A station is an l2.Port of its own.

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/otfabric/go-profinet"
	"github.com/otfabric/go-profinet/ethernet"
	"github.com/otfabric/go-profinet/l2"
)

// shared is an interface the stations share.
type shared struct {
	port    l2.Port
	mu      sync.Mutex
	vports  []*vport
	done    chan struct{}
	closing atomic.Bool
	lost    func(error) // the interface ended without Close (an adapter reset, a driver restart)
}

// newShared starts reading p; lost (may be nil) hears when p ends without Close, on a goroutine
// of its own.
func newShared(p l2.Port, lost func(error)) *shared {
	sh := &shared{port: p, done: make(chan struct{}), lost: lost}
	go sh.run()
	return sh
}

// vport is a station's port on a shared interface.
type vport struct {
	sh      *shared
	mac     ethernet.MAC
	in      chan []byte
	closed  chan struct{}
	once    sync.Once
	dropped atomic.Uint64 // frames its queue had no room for
	rx, tx  gaps          // the cyclic frames it got (the PLC's outputs) and sent (its inputs)
}

// gaps keeps the longest gap between two cyclic real-time frames of a FrameID, where they enter
// and leave the tool: how late the PLC's outputs came at most, and the station's own inputs.
type gaps struct {
	mu   sync.Mutex
	last map[uint16]time.Time
	max  map[uint16]time.Duration
}

func (g *gaps) note(f []byte, now time.Time) {
	id, ok := cyclicID(f)
	if !ok {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.last == nil {
		g.last, g.max = map[uint16]time.Time{}, map[uint16]time.Duration{}
	}
	if t, ok := g.last[id]; ok && now.Sub(t) > g.max[id] {
		g.max[id] = now.Sub(t)
	}
	g.last[id] = now
}

// longest is the longest gap of id since its reset.
func (g *gaps) longest(id uint16) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.max[id]
}

// reset starts id's measurement anew (a new connection: the gap to the last one's frames is none).
func (g *gaps) reset(id uint16) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.last, id)
	delete(g.max, id)
}

// cyclicID is the FrameID of a cyclic real-time frame (0x8000-0xFBFF: RT_CLASS_2, RT_CLASS_1,
// RT_CLASS_UDP), with or without a VLAN tag.
func cyclicID(f []byte) (uint16, bool) {
	i := 12
	if len(f) >= 16 && binary.BigEndian.Uint16(f[12:14]) == 0x8100 {
		i = 16
	}
	if len(f) < i+4 || binary.BigEndian.Uint16(f[i:i+2]) != 0x8892 {
		return 0, false
	}
	id := binary.BigEndian.Uint16(f[i+2 : i+4])
	return id, id >= 0x8000 && id <= 0xFBFF
}

// open gives a station a port with its own MAC address.
func (sh *shared) open(mac ethernet.MAC) (*vport, error) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	for _, v := range sh.vports {
		if v.mac == mac {
			return nil, fmt.Errorf("two stations with the MAC address %s", mac)
		}
	}
	v := &vport{sh: sh, mac: mac, in: make(chan []byte, 256), closed: make(chan struct{})}
	sh.vports = append(sh.vports, v)
	return v, nil
}

// raiseReader runs first on the interface's reader goroutine: on Windows it gives the reader a
// thread of its own at time-critical priority, so that it takes a frame as soon as it arrives.
var raiseReader = func() {}

func (sh *shared) run() {
	defer close(sh.done)
	raiseReader()
	buf := make([]byte, sh.port.MTU()+ethernet.HeaderLen+ethernet.VLANTagLen+64)
	for {
		n, err := sh.port.ReadFrame(context.Background(), buf)
		if err != nil {
			sh.mu.Lock()
			vs := append([]*vport(nil), sh.vports...)
			sh.mu.Unlock()
			for _, v := range vs {
				v.Close()
			}
			if !sh.closing.Load() && sh.lost != nil {
				go sh.lost(err)
			}
			return
		}
		if n < 14 {
			continue
		}
		now := time.Now()
		var dst, src ethernet.MAC
		copy(dst[:], buf[:6])
		copy(src[:], buf[6:12])
		group := dst[0]&1 == 1 // (multicast and broadcast)
		var f []byte           // (one copy for all the stations it is for: a port's reader copies it out)
		sh.mu.Lock()
		if sh.sentHere(src) {
			sh.mu.Unlock()
			continue
		}
		for _, v := range sh.vports {
			if !group && v.mac != dst {
				continue
			}
			if f == nil {
				f = append([]byte(nil), buf[:n]...)
				if !group && ethernet.MAC(f[6:12]) == sh.port.HardwareAddr() {
					sealChecksums(f) // (the computer's own stack sent it: see sealChecksums)
				}
			}
			if !group {
				v.rx.note(f, now)
			}
			select {
			case v.in <- f:
			default:
				if d := v.dropped.Add(1); d&(d-1) == 0 { // (1, 2, 4, 8, ...: not one line per frame)
					log.Printf("station %s: %d frames dropped so far, its queue was full", v.mac, d)
				}
			}
		}
		sh.mu.Unlock()
	}
}

// sentHere tells whether a station sent a frame from src (sh.mu held). Some interfaces hand their
// reader the frames sent through them (Npcap does): no station takes its own frame or a sibling's
// (a station would see itself or a sibling as its LLDP neighbour). The interface's own MAC is not
// a station's here: the computer's own frames carry it, and a PLC on the computer sends them.
func (sh *shared) sentHere(src ethernet.MAC) bool {
	if src == sh.port.HardwareAddr() {
		return false
	}
	for _, v := range sh.vports {
		if v.mac == src {
			return true
		}
	}
	return false
}

// Close closes the interface; its stations' ports end with it.
func (sh *shared) Close() error {
	sh.closing.Store(true)
	err := sh.port.Close()
	<-sh.done
	return err
}

func (v *vport) ReadFrame(ctx context.Context, p []byte) (int, error) {
	select {
	case f := <-v.in:
		return copy(p, f), nil
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-v.closed:
		return 0, fmt.Errorf("station port %s: %w", v.mac, profinet.ErrClosed)
	}
}

func (v *vport) WriteFrame(ctx context.Context, p []byte) error {
	select {
	case <-v.closed:
		return fmt.Errorf("station port %s: %w", v.mac, profinet.ErrClosed)
	default:
	}
	v.tx.note(p, time.Now())
	return v.sh.port.WriteFrame(ctx, p)
}

func (v *vport) HardwareAddr() ethernet.MAC { return v.mac }

func (v *vport) MTU() int { return v.sh.port.MTU() }

func (v *vport) Close() error {
	v.once.Do(func() {
		close(v.closed)
		v.sh.mu.Lock()
		for i, o := range v.sh.vports {
			if o == v {
				v.sh.vports = append(v.sh.vports[:i], v.sh.vports[i+1:]...)
				break
			}
		}
		v.sh.mu.Unlock()
	})
	return nil
}

// JoinMulticast passes on to an interface that filters multicast frames. LeaveMulticast does
// nothing: the stations share the interface's groups (go-profinet leaves none; closing the
// interface leaves them all).
func (v *vport) JoinMulticast(g ethernet.MAC) error { return l2.JoinMulticast(v.sh.port, g) }

func (v *vport) LeaveMulticast(ethernet.MAC) error { return nil }

// LinkUp is the interface's link state, when it reports one.
func (v *vport) LinkUp() bool {
	if ls, ok := v.sh.port.(l2.LinkStater); ok {
		return ls.LinkUp()
	}
	return true
}

// stationMAC is a station's MAC address: the configuration's, else one made from the interface's
// and the station's name (locally administered, the same on every start).
func stationMAC(configured string, iface ethernet.MAC, name string) (ethernet.MAC, error) {
	if configured != "" {
		m, err := ethernet.ParseMAC(configured)
		if err != nil {
			return ethernet.MAC{}, fmt.Errorf("station %q: MAC %q: %w", name, configured, err)
		}
		if m[0]&1 == 1 {
			return ethernet.MAC{}, fmt.Errorf("station %q: MAC %s is a group address", name, m)
		}
		return m, nil
	}
	h := fnv.New64a()
	h.Write(iface[:])
	h.Write([]byte(name))
	sum := h.Sum(nil)
	return ethernet.MAC{0x02, sum[0], sum[1], sum[2], sum[3], sum[4]}, nil
}

// sealChecksums fills in the IPv4 header and UDP checksums of a frame this computer's own IP
// stack sent to a station. The stack leaves them to the network card (checksum offload), so the
// copy the interface hands to listeners carries unfinished ones, and a station's stack would
// drop the frame: a PLC on the same computer could find a station (DCP) but not connect to it.
func sealChecksums(f []byte) {
	if len(f) < 14+20 || binary.BigEndian.Uint16(f[12:14]) != 0x0800 {
		return
	}
	ip := f[14:]
	hl := int(ip[0]&0x0f) * 4
	if ip[0]>>4 != 4 || hl < 20 || len(ip) < hl {
		return
	}
	total := int(binary.BigEndian.Uint16(ip[2:4]))
	if total < hl || total > len(ip) {
		return
	}
	ip[10], ip[11] = 0, 0
	binary.BigEndian.PutUint16(ip[10:12], ^fold(sum16(ip[:hl], 0)))
	if ip[9] != 17 || binary.BigEndian.Uint16(ip[6:8])&0x3fff != 0 { // (UDP, not a fragment)
		return
	}
	udp := ip[hl:total]
	if len(udp) < 8 || binary.BigEndian.Uint16(udp[6:8]) == 0 { // (0: sent without a checksum)
		return
	}
	n := int(binary.BigEndian.Uint16(udp[4:6]))
	if n < 8 || n > len(udp) {
		return
	}
	udp = udp[:n]
	udp[6], udp[7] = 0, 0
	pseudo := sum16(ip[12:20], 17+uint32(n)) // (source, destination, protocol, length)
	c := ^fold(sum16(udp, pseudo))
	if c == 0 {
		c = 0xffff
	}
	binary.BigEndian.PutUint16(udp[6:8], c)
}

// sum16 adds b as big-endian 16-bit words to sum (the Internet checksum, before folding).
func sum16(b []byte, sum uint32) uint32 {
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(b[i])<<8 | uint32(b[i+1])
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	return sum
}

func fold(sum uint32) uint16 {
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return uint16(sum)
}
