package main

// PLCopen TC6 2.01 export of a single configured IO-Link port. The FB has
// scalar BYTE pins so each one can be mapped to an I/O byte of the master's port.

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var plcIdentPart = regexp.MustCompile(`[^A-Za-z0-9]+`)

func plcIdent(s string) string {
	s = strings.Trim(plcIdentPart.ReplaceAllString(s, "_"), "_") // (no two underscores in a row: IEC 61131-3 forbids them)
	if s == "" {
		return "Signal"
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "N_" + s
	}
	return s
}

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func xmlAttr(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(xmlText(s), `"`, "&quot;"), "'", "&apos;")
}

func plcType(ch IOLinkSignal) string {
	if ch.Scale != nil || ch.Offset != 0 { // (a scaled bit too: 0 or 1 times its scale, plus its offset)
		return "LREAL"
	}
	return map[string]string{"bool": "BOOL", "uint": "UDINT", "int": "DINT", "float32": "REAL"}[ch.kind()]
}

// stFloat is an IEC 61131-3 REAL literal (digits, a point, digits).
func stFloat(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

func stComment(s string) string {
	s = strings.ReplaceAll(s, "*)", "* )")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "\r", " ")
}

// plcopenPort is a function block for the PLC (PLCopen XML) for a port's device: its pins are the
// bytes of the port submodule's input and output data, which the PLC maps to the master's IO data
// in order, and one pin per channel of the device. pqi tells the layout: data then PQI (the
// IO-Link profile's), else the status byte first.
func plcopenPort(pc IOLinkPortConfig, pqi bool, inLen, outLen int) ([]byte, string, error) {
	inBytes, outBytes := (pc.PDInBits+7)/8, (pc.PDOutBits+7)/8
	if pc.Port < 1 || inLen < inBytes+1 || outLen < outBytes || inLen > 1440 || outLen > 1440 {
		return nil, "", fmt.Errorf("IO-Link port %d: a submodule of %d input and %d output bytes for %d and %d bytes of process data", pc.Port, inLen, outLen, inBytes, outBytes)
	}
	if err := checkChannels(pc, map[string]bool{}); err != nil {
		return nil, "", err
	}
	name := fmt.Sprintf("FB_IOL_%s_P%d", plcIdent(pc.Name), pc.Port)
	type variable struct{ name, kind string }
	inputs, outputs := []variable{}, []variable{}
	for i := 0; i < inLen; i++ {
		inputs = append(inputs, variable{fmt.Sprintf("InByte%d", i), "BYTE"})
	}
	for i := 0; i < outLen; i++ {
		inputs = append(inputs, variable{fmt.Sprintf("BaseOutByte%d", i), "BYTE"})
		outputs = append(outputs, variable{fmt.Sprintf("OutByte%d", i), "BYTE"})
	}
	outputs = append(outputs, variable{"Connected", "BOOL"}, variable{"DataValid", "BOOL"}, variable{"EventPending", "BOOL"})
	pins := make([]string, len(pc.Channels))
	for i, ch := range pc.Channels {
		pins[i] = fmt.Sprintf("%s_%d", plcIdent(ch.Name), i+1)
		if ch.Dir == "out" {
			pins[i] = "Set_" + pins[i]
			inputs = append(inputs, variable{pins[i], plcType(ch)})
		} else {
			outputs = append(outputs, variable{pins[i], plcType(ch)})
		}
	}
	var st strings.Builder
	fmt.Fprintf(&st, "(* %s: port %d, vendor %d, device %d; IODD %s, variant %s. *)\n", name, pc.Port, pc.VendorID, pc.DeviceID, stComment(pc.IODD), stComment(pc.Variant))
	data := 0 // (the first data byte)
	if pqi {
		q := inLen - 1
		fmt.Fprintf(&st, "(* PQI in InByte%d: DC device connected, DE device error, PQ data valid *)\nConnected := (InByte%d AND 16#20) <> 0;\nDataValid := (InByte%d AND 16#80) <> 0;\nEventPending := (InByte%d AND 16#40) <> 0;\n", q, q, q, q)
	} else {
		data = 1
		st.WriteString("Connected := (InByte0 AND 16#01) <> 0;\nDataValid := (InByte0 AND 16#02) <> 0;\nEventPending := (InByte0 AND 16#04) <> 0;\n")
	}
	scaled := func(ch IOLinkSignal) (float64, bool) {
		if ch.Scale == nil && ch.Offset == 0 {
			return 1, false
		}
		if ch.Scale == nil {
			return 1, true
		}
		return *ch.Scale, true
	}
	for i, ch := range pc.Channels {
		if ch.Dir == "out" {
			continue
		}
		o, n := ch.BitOffset, ch.BitLength
		fmt.Fprintf(&st, "(* %s: %d bit at offset %d%s *)\nFieldRaw := 0;\n", stComment(cmp.Or(ch.Name, ch.ID)), n, o, unitNote(ch))
		for k := inBytes - 1 - (o+n-1)/8; k <= inBytes-1-o/8; k++ {
			fmt.Fprintf(&st, "FieldRaw := SHL(FieldRaw, 8) OR BYTE_TO_LWORD(InByte%d);\n", data+k)
		}
		fmt.Fprintf(&st, "FieldRaw := SHR(FieldRaw, %d) AND 16#%X;\n", o%8, uint64(1)<<n-1)
		from := "LWORD_TO_LREAL(FieldRaw)"
		_, isScaled := scaled(ch)
		switch ch.kind() {
		case "bool":
			if !isScaled {
				fmt.Fprintf(&st, "%s := FieldRaw <> 0;\n", pins[i])
				continue
			}
		case "int":
			fmt.Fprintf(&st, "SignedRaw := LWORD_TO_LINT(FieldRaw);\nIF (FieldRaw AND 16#%X) <> 0 THEN SignedRaw := SignedRaw - %d; END_IF;\n", uint64(1)<<(n-1), uint64(1)<<n)
			from = "LINT_TO_LREAL(SignedRaw)"
		case "float32":
			st.WriteString("FloatBits := LWORD_TO_DWORD(FieldRaw);\nFloatPtr := ADR(FloatBits);\n")
			from = "REAL_TO_LREAL(FloatPtr^)"
		}
		if scale, ok := scaled(ch); ok {
			fmt.Fprintf(&st, "%s := %s * %s + %s;\n", pins[i], from, stFloat(scale), stFloat(ch.Offset))
			continue
		}
		switch ch.kind() {
		case "int":
			fmt.Fprintf(&st, "%s := LINT_TO_DINT(SignedRaw);\n", pins[i])
		case "float32":
			fmt.Fprintf(&st, "%s := FloatPtr^;\n", pins[i])
		default:
			fmt.Fprintf(&st, "%s := LWORD_TO_UDINT(FieldRaw);\n", pins[i])
		}
	}
	for k := 0; k < outLen; k++ {
		fmt.Fprintf(&st, "OutByte%d := BaseOutByte%d;\n", k, k)
	}
	for i, ch := range pc.Channels {
		if ch.Dir != "out" {
			continue
		}
		o, n, v := ch.BitOffset, ch.BitLength, pins[i]
		lo, hi := int64(0), int64(1)<<n-1
		if ch.kind() == "int" {
			lo, hi = -(int64(1) << (n - 1)), int64(1)<<(n-1)-1
		}
		fmt.Fprintf(&st, "(* %s: %d bit at offset %d%s *)\n", stComment(cmp.Or(ch.Name, ch.ID)), n, o, unitNote(ch))
		scale, isScaled := scaled(ch)
		switch {
		case ch.kind() == "float32":
			if isScaled {
				fmt.Fprintf(&st, "EngineeringRaw := (%s - %s) / %s;\nFloatPtr := ADR(FloatBits);\nFloatPtr^ := LREAL_TO_REAL(EngineeringRaw);\n", v, stFloat(ch.Offset), stFloat(scale))
			} else {
				fmt.Fprintf(&st, "FloatPtr := ADR(FloatBits);\nFloatPtr^ := %s;\n", v)
			}
			st.WriteString("OutFieldRaw := DWORD_TO_LWORD(FloatBits);\n")
		case ch.kind() == "bool" && !isScaled:
			fmt.Fprintf(&st, "OutFieldRaw := BOOL_TO_LWORD(%s);\n", v)
		default:
			if isScaled {
				fmt.Fprintf(&st, "OutSigned := LREAL_TO_LINT((%s - %s) / %s);\n", v, stFloat(ch.Offset), stFloat(scale))
			} else if ch.kind() == "int" {
				fmt.Fprintf(&st, "OutSigned := DINT_TO_LINT(%s);\n", v)
			} else {
				fmt.Fprintf(&st, "OutSigned := UDINT_TO_LINT(%s);\n", v)
			}
			fmt.Fprintf(&st, "IF OutSigned < %d THEN OutSigned := %d; ELSIF OutSigned > %d THEN OutSigned := %d; END_IF;\n", lo, lo, hi, hi)
			if ch.kind() == "int" {
				fmt.Fprintf(&st, "IF OutSigned < 0 THEN OutSigned := OutSigned + %d; END_IF;\n", int64(1)<<n)
			}
			st.WriteString("OutFieldRaw := LINT_TO_LWORD(OutSigned);\n")
		}
		for e := o / 8; e <= (o+n-1)/8; e++ { // (each byte the field touches, counted from the last)
			k := outBytes - 1 - e
			low, high := max(0, o-e*8), min(7, o+n-1-e*8)
			mask := (0xFF >> (7 - high)) &^ (1<<low - 1)
			part := fmt.Sprintf("SHR(OutFieldRaw, %d)", e*8-o)
			if e*8 < o {
				part = fmt.Sprintf("SHL(OutFieldRaw, %d)", o-e*8)
			}
			fmt.Fprintf(&st, "OutByte%d := (OutByte%d AND 16#%02X) OR (LWORD_TO_BYTE(%s) AND 16#%02X);\n", k, k, 0xFF&^mask, part, mask)
		}
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<project xmlns="http://www.plcopen.org/xml/tc6_0201" xmlns:xhtml="http://www.w3.org/1999/xhtml">` + "\n")
	fmt.Fprintf(&b, `<fileHeader companyName="pn-device-sim" productName="IO-Link PLCopen exporter" productVersion="1" creationDateTime="%s"/>`, time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, `<contentHeader name="%s"><coordinateInfo><fbd><scaling x="1" y="1"/></fbd><ld><scaling x="1" y="1"/></ld><sfc><scaling x="1" y="1"/></sfc></coordinateInfo></contentHeader>`, xmlAttr(name))
	b.WriteString("<types><dataTypes/><pous>")
	fmt.Fprintf(&b, `<pou name="%s" pouType="functionBlock"><interface>`, xmlAttr(name))
	writeVars := func(tag string, vars []variable) {
		if len(vars) == 0 {
			return
		}
		b.WriteString("<" + tag + ">")
		for _, v := range vars {
			typ := "<" + v.kind + "/>"
			if v.kind == "POINTER TO REAL" {
				typ = "<pointer><baseType><REAL/></baseType></pointer>"
			}
			fmt.Fprintf(&b, `<variable name="%s"><type>%s</type></variable>`, xmlAttr(v.name), typ)
		}
		b.WriteString("</" + tag + ">")
	}
	writeVars("inputVars", inputs)
	writeVars("outputVars", outputs)
	writeVars("localVars", []variable{{"FieldRaw", "LWORD"}, {"SignedRaw", "LINT"}, {"FloatBits", "DWORD"}, {"FloatPtr", "POINTER TO REAL"},
		{"EngineeringRaw", "LREAL"}, {"OutFieldRaw", "LWORD"}, {"OutSigned", "LINT"}})
	b.WriteString(`</interface><body><ST><xhtml:xhtml>`)
	b.WriteString(xmlText(st.String()))
	b.WriteString(`</xhtml:xhtml></ST></body></pou></pous></types><instances><configurations/></instances></project>`)
	return []byte(b.String()), name, nil
}

func unitNote(ch IOLinkSignal) string {
	if ch.Unit == "" {
		return ""
	}
	return "; " + stComment(ch.Unit)
}
