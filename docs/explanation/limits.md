# Limits

pn-device-sim is a teaching and laboratory tool for higher education. It is not a PROFINET
device, not certified, and not for production systems or networks.

- **Real time:** RT class 1 and conformance class A, over the computer's network interface. No
  IRT, no isochronous mode, no media redundancy, no safety protocols.
- **Not certified:** it is not tested for conformance. A PLC may treat it differently from a
  certified device.
- **Signals:** I/O data are values; parameters other than a channel's range have no effect on
  them.
- **Faults:** a submodule reports the same fault on its input and output channel with the same
  number only once at a time. Faults are raised regardless of the module's diagnostic settings.
- **Parameters** of port and interface submodules are not shown.
- **Addresses of their own** on a real interface need promiscuous mode on that interface; some
  networks (virtual switches, wireless) do not pass frames for other MAC addresses.
- **Security:** the page and the API have no login. They listen on `127.0.0.1` unless told
  otherwise.
