package apt

import (
	"slices"
	"strings"
	"testing"
)

// apt-get -s dist-upgrade on a Debian 13 machine some security updates and a point release behind
// (apt 3.0, as root: no simulation note). Many security updates are in the main archive too after a
// point release: the candidate has both origins.
const trixieDistUpgrade = `Reading package lists...
Building dependency tree...
Reading state information...
Calculating upgrade...
The following packages will be upgraded:
  base-files bind9-dnsutils bind9-host bind9-libs libc6:i386 libssl3t64 openssl
  openssl-provider-legacy
8 upgraded, 0 newly installed, 0 to remove and 0 not upgraded.
Inst base-files [13.8+deb13u6] (13.8+deb13u8 Debian:13.6/stable [amd64])
Conf base-files (13.8+deb13u8 Debian:13.6/stable [amd64])
Inst bind9-dnsutils [1:9.20.23-1~deb13u1] (1:9.20.30-1~deb13u1 Debian:13.6/stable, Debian-Security:13/stable-security [amd64]) []
Inst bind9-host [1:9.20.23-1~deb13u1] (1:9.20.30-1~deb13u1 Debian:13.6/stable, Debian-Security:13/stable-security [amd64]) []
Inst bind9-libs [1:9.20.23-1~deb13u1] (1:9.20.30-1~deb13u1 Debian:13.6/stable, Debian-Security:13/stable-security [amd64])
Inst libc6:i386 [2.41-12] (2.41-12+deb13u1 Debian:13.6/stable [i386])
Inst openssl-provider-legacy [3.5.1-1] (3.5.1-1+deb13u1 Debian-Security:13/stable-security [amd64]) [openssl:amd64 libssl3t64:amd64 ]
Inst openssl [3.5.1-1] (3.5.1-1+deb13u1 Debian-Security:13/stable-security [amd64]) [libssl3t64:amd64 ]
Inst libssl3t64 [3.5.1-1] (3.5.1-1+deb13u1 Debian-Security:13/stable-security [amd64])
Conf bind9-libs (1:9.20.30-1~deb13u1 Debian:13.6/stable, Debian-Security:13/stable-security [amd64])
Conf bind9-host (1:9.20.30-1~deb13u1 Debian:13.6/stable, Debian-Security:13/stable-security [amd64])
Conf bind9-dnsutils (1:9.20.30-1~deb13u1 Debian:13.6/stable, Debian-Security:13/stable-security [amd64])
Conf libc6:i386 (2.41-12+deb13u1 Debian:13.6/stable [i386])
Conf libssl3t64 (3.5.1-1+deb13u1 Debian-Security:13/stable-security [amd64])
Conf openssl (3.5.1-1+deb13u1 Debian-Security:13/stable-security [amd64])
Conf openssl-provider-legacy (3.5.1-1+deb13u1 Debian-Security:13/stable-security [amd64])
`

func TestParseAptSimulation(t *testing.T) {
	got, err := ParseSimulation(trixieDistUpgrade)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 8 {
		t.Fatalf("%d changes: %+v", len(got), got)
	}
	want := Change{Action: Upgrade, Package: "bind9-dnsutils", From: "1:9.20.23-1~deb13u1", Version: "1:9.20.30-1~deb13u1",
		Origins: []string{"Debian:13.6/stable", "Debian-Security:13/stable-security"}}
	if c := got[1]; c.Action != want.Action || c.Package != want.Package || c.From != want.From || c.Version != want.Version || !slices.Equal(c.Origins, want.Origins) {
		t.Errorf("bind9-dnsutils: %+v", c)
	}
	if c := got[4]; c.Package != "libc6:i386" || c.Version != "2.41-12+deb13u1" || !slices.Equal(c.Origins, []string{"Debian:13.6/stable"}) {
		t.Errorf("a foreign architecture's package: %+v", c)
	}
	if c := got[5]; c.Package != "openssl-provider-legacy" || c.Version != "3.5.1-1+deb13u1" {
		t.Errorf("a line with the packages it breaks: %+v", c)
	}

	// The task's own example, with a new dependency and a removal.
	one, err := ParseSimulation(`NOTE: This is only a simulation!
      apt-get needs root privileges for real execution.
Inst bind9-libs [1:9.20.11-4] (1:9.20.15-1~deb13u1 Debian-Security:13/stable-security [amd64])
Inst linux-image-6.12.57+deb13-amd64 (6.12.57-1 Debian-Security:13/stable-security [amd64])
Remv libfoo1 [1.0-1]
Purg libbar2 [2.0-1] [libbaz:amd64 ]
Conf bind9-libs (1:9.20.15-1~deb13u1 Debian-Security:13/stable-security [amd64])
`)
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{}
	for _, c := range one {
		lines = append(lines, c.Line())
	}
	if got := strings.Join(lines, "\n"); got != `upgrade bind9-libs 1:9.20.11-4 -> 1:9.20.15-1~deb13u1 (Debian-Security:13/stable-security)
install linux-image-6.12.57+deb13-amd64 6.12.57-1 (Debian-Security:13/stable-security)
remove libfoo1 1.0-1
remove libbar2 2.0-1` {
		t.Errorf("lines:\n%s", got)
	}

	for _, bad := range []string{
		"Inst",
		"Remv\tlibfoo1 [1.0-1]",
		"Purg",
		"Inst bind9-libs ( Debian:13/stable [amd64])",
		"Inst bind9-libs [1:9.20.11-4]",                       // no candidate
		"Inst Bind9 [1] (2 Debian:13/stable [amd64])",         // not a package name
		"Inst bind9-libs [1] (2;rm Debian:13/stable [amd64])", // not a version
		"Inst bind9-libs [1] (2 (Debian:13/stable [amd64])",   // a parenthesis inside
		"Remv libfoo1 [1.0-1] (2.0 Debian:13/stable [amd64])", // a removal that installs
	} {
		if rows, err := ParseSimulation(trixieDistUpgrade + bad + "\n"); err == nil || rows != nil {
			t.Errorf("read %q", bad)
		}
	}
}

// The packages to upgrade are those whose candidate comes from one of the origins, pinned to it: the
// security archive's alone, or with the point release's too.
func TestUpgradesFromTheDeclaredOrigins(t *testing.T) {
	sim, err := ParseSimulation(trixieDistUpgrade)
	if err != nil {
		t.Fatal(err)
	}
	security := UpgradesFrom(sim, []string{"Debian-Security:"})
	if want := []string{"bind9-dnsutils=1:9.20.30-1~deb13u1", "bind9-host=1:9.20.30-1~deb13u1", "bind9-libs=1:9.20.30-1~deb13u1",
		"libssl3t64=3.5.1-1+deb13u1", "openssl-provider-legacy=3.5.1-1+deb13u1", "openssl=3.5.1-1+deb13u1"}; !slices.Equal(security, want) {
		t.Errorf("security:\n got %v\nwant %v", security, want)
	}
	both := UpgradesFrom(sim, []string{"Debian-Security:", "Debian:"})
	if len(both) != 8 || !slices.Contains(both, "base-files=13.8+deb13u8") || !slices.Contains(both, "libc6:i386=2.41-12+deb13u1") {
		t.Errorf("security and point release: %v", both)
	}
	// "Debian:" is not a beginning of "Debian-Security:...".
	if point := UpgradesFrom(sim, []string{"Debian:"}); len(point) != 5 || slices.Contains(point, "openssl=3.5.1-1+deb13u1") {
		t.Errorf("point release: %v", point)
	}
	if none := UpgradesFrom(sim, []string{"Ubuntu:"}); len(none) != 0 {
		t.Errorf("another distribution's: %v", none)
	}
	for _, pin := range both {
		if _, _, ok := SplitPin(pin); !ok {
			t.Errorf("%q is not a pin mamelet passes", pin)
		}
	}
}

// The change set's digest is of its lines whatever their order, and changes with any of them.
func TestChangeSetDigest(t *testing.T) {
	a := []Change{{Action: "upgrade", Package: "b", From: "1", Version: "2", Origins: []string{"Y:1/s", "X:1/s"}}, {Action: "install", Package: "a", Version: "1"}}
	b := []Change{{Action: "install", Package: "a", Version: "1"}, {Action: "upgrade", Package: "b", From: "1", Version: "2", Origins: []string{"X:1/s", "Y:1/s"}}}
	sa, da := Canonical(a)
	_, db := Canonical(b)
	if da != db || sa[0].Package != "a" || sa[1].Origins[0] != "X:1/s" {
		t.Errorf("%s %s %+v", da, db, sa)
	}
	c := slices.Clone(b)
	c[1].From = "0"
	if _, dc := Canonical(c); dc == da {
		t.Error("another installed version, the same digest")
	}
	if _, empty := Canonical(nil); !strings.HasPrefix(empty, "sha256:") {
		t.Errorf("empty %s", empty)
	}
}
