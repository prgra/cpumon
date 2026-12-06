//go:build darwin

package net

import "testing"

// netstatOutput is a trimmed `netstat -ib` dump of a MacBook Pro: the same
// interface appears once per address family, plus a pile of virtual links
// and unplugged Thunderbolt bridges (mtu 0).
const netstatOutput = `Name  Mtu Network       Address              Ipkts Ierrs    Ibytes                        Opkts Oerrs     Obytes  Coll
lo0   16384 <Link#1>    0:0:0:0:0:0:1        1204     0  1548204                        1204     0  1548204       0
lo0   16384 <Link#1>                             0     0      0                           0     0      0       0
en0   16384 <Link#3>    36:21:1d:7e:9b:0c     98211     0 98211420                     45120     0 61204880       0
en0   16384 fe80::/64   %en0                     1     0     120                         1     0     140       0
en0   16384 192.168.1.0 192.168.1.42          98210     0 98211300                     45119     0 61204740       0
en1   16384 <Link#4>    36:21:1d:7e:9b:0d     1201     0  180150                         980     0  120300       0
en2     0 <Link#5>                             0     0      0                           0     0      0       0
en3     0 <Link#6>                             0     0      0                           0     0      0       0
en4     0 <Link#7>                             0     0      0                           0     0      0       0
awdl0  16384 <Link#8>    36:21:1d:7e:9b:10      312     0   41288                         190     0   25114       0
llw0    16384 <Link#9>   36:21:1d:7e:9b:11        0     0      0                           0     0      0       0
utun0  2000 <Link#10>                          812     0  104880                        1044     0  132900       0
utun3  1396 <Link#14>                        4120     0 4820116                        3980     0  604220       0
bridge0 1500 <Link#16>                          18     0    3120                          22     0    4010       0
gif0    1280 <Link#2>                           0     0      0                           0     0      0       0
stf0    1280 <Link#11>                          0     0      0                           0     0      0       0
anpi0  1500 <Link#12>                           0     0      0                           0     0      0       0
vmnet8  1500 <Link#13>                          96     0   11020                          74     0    9104       0
`

// networksetupOutput is the `networksetup -listallhardwareports` dump for
// the same machine (note: the Thunderbolt bridges are not plugged in).
const networksetupOutput = `Ethernet Adapter

Hardware Port: Thunderbolt Bridge
Device: en2

Hardware Port: Thunderbolt Bridge
Device: en3

Hardware Port: Thunderbolt Bridge
Device: en4

Hardware Port: Wi-Fi
Device: en0

Hardware Port: Bluetooth PAN
Device: bridge0
`

func TestParseNetstatWithHardwareWhitelist(t *testing.T) {
	hw := map[string]string{"en0": "Wi-Fi", "en2": "Thunderbolt Bridge", "bridge0": "Bluetooth PAN"}
	names, rx, _ := parseNetstat(netstatOutput, hw, nil)
	// en2 is down (mtu 0) and bridge0 is virtual → only Wi-Fi survives.
	if len(names) != 1 || names[0] != "en0" {
		t.Fatalf("names = %v, want [en0]", names)
	}
	// en0 must be counted once, with the link-level counters — not summed
	// over its fe80:: and 192.168.1.0 rows.
	if rx[0] != 98211420 {
		t.Errorf("en0 rx = %d, want 98211420", rx[0])
	}
}

func TestParseNetstatWithoutWhitelist(t *testing.T) {
	names, _, _ := parseNetstat(netstatOutput, nil, nil)
	want := map[string]bool{"en0": true, "en1": true}
	if len(names) != len(want) {
		t.Fatalf("names = %v, want exactly %v", names, want)
	}
	for _, n := range names {
		if !want[n] {
			t.Errorf("unexpected interface %q kept", n)
		}
		if isVirtual(n) != "" {
			t.Errorf("virtual interface %q passed the filter", n)
		}
	}
}

// ifconfigOutput mimics a Mac with Wi-Fi on en0 and a pile of unconfigured
// Thunderbolt/USB-C en ports: they are UP with mtu 1500 but own no address.
const ifconfigOutput = `lo0: flags=8049<UP,LOOPBACK,RUNNING,MULTICAST> mtu 16384
	inet 127.0.0.1 netmask 0xff000000
en0: flags=8863<UP,BROADCAST,SMART,RUNNING,SIMPLEX,MULTICAST> mtu 1500
	inet 192.168.1.42 netmask 0xffffff00 broadcast 192.168.1.255
en1: flags=8863<UP,BROADCAST,SMART,RUNNING,SIMPLEX,MULTICAST> mtu 1500
	media: autoselect
	status: inactive
en2: flags=8863<UP,BROADCAST,SMART,RUNNING,SIMPLEX,MULTICAST> mtu 1500
	media: autoselect
	status: inactive
en3: flags=8963<UP,BROADCAST,SMART,RUNNING,PROMISC,SIMPLEX,MULTICAST> mtu 1500
	media: autoselect
	status: active
bridge0: flags=8863<UP,BROADCAST,SMART,RUNNING,SIMPLEX,MULTICAST> mtu 1500
	member: en1 flags=3<LEARNING,DISCOVER>
	member: en3 flags=3<LEARNING,DISCOVER>
utun0: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> mtu 1380
	inet 10.0.0.2 --> 10.0.0.1 netmask 0xffffffff
`

func TestParseIfconfigActive(t *testing.T) {
	act := parseIfconfig(ifconfigOutput)
	want := map[string]bool{"lo0": true, "en0": true, "utun0": true}
	if len(act) != len(want) {
		t.Fatalf("active = %v, want %v", act, want)
	}
	for n := range want {
		if !act[n] {
			t.Errorf("%q missing from active set", n)
		}
	}
}

// Machines whose hardware-port whitelist is useless (every Thunderbolt
// bridge shows up as a hardware port) still end up with only the
// address-owning interface tracked.
func TestParseNetstatActiveFilter(t *testing.T) {
	hw := map[string]string{"en0": "Wi-Fi", "en1": "Thunderbolt 1", "en2": "Thunderbolt 2", "en3": "Thunderbolt 3"}
	act := map[string]bool{"en0": true, "lo0": true}
	names, _, _ := parseNetstat(netstatOutput, hw, act)
	if len(names) != 1 || names[0] != "en0" {
		t.Fatalf("names = %v, want [en0]", names)
	}
}

func TestParseNetworksetupOutput(t *testing.T) {
	r := &Reader{}
	// exercise the parser directly (no networksetup binary in CI)
	hw := parseHardwarePorts(networksetupOutput)
	if hw["en0"] != "Wi-Fi" || hw["en2"] != "Thunderbolt Bridge" || hw["bridge0"] != "Bluetooth PAN" {
		t.Errorf("hw = %v", hw)
	}
	_ = r
}

func TestIsVirtualDarwin(t *testing.T) {
	for _, name := range []string{"lo0", "utun3", "awdl0", "llw0", "bridge0", "gif0", "stf0", "anpi0", "vmnet8", "ap1", "ppp0"} {
		if isVirtual(name) == "" {
			t.Errorf("isVirtual(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"en0", "en5", "eth0"} {
		if isVirtual(name) != "" {
			t.Errorf("isVirtual(%q) = true, want false", name)
		}
	}
}
