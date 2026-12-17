package mamelet

import (
	"slices"
	"testing"

	"github.com/ieyoukan/mamela/internal/noderev"
)

func TestAPTRejectsArgumentsBeforeCallingRunner(t *testing.T) {
	os := newFakeOS()
	s := &System{Runner: os}
	for _, pins := range [][]string{nil, {"--allow-unauthenticated"}, {"nginx=1", "other"}, {"nginx=1 --reinstall"}, {"nginx="}} {
		if _, err := s.SimulateUpgrade(t.Context(), pins); err == nil {
			t.Errorf("simulated %q", pins)
		}
		if err := s.Upgrade(t.Context(), pins); err == nil {
			t.Errorf("upgraded %q", pins)
		}
	}
	if err := s.Install(t.Context(), "--reinstall"); err == nil {
		t.Error("installed an option")
	}
	if len(os.commands) != 0 {
		t.Errorf("ran %q", os.commands)
	}
}

func TestAPTSimulationWireFormats(t *testing.T) {
	const origin = "Debian:13/stable"
	const sim = "Inst nginx [1] (2 Debian:13/stable, Debian:13/stable [amd64]) [libc6:amd64 ]\nPurg oldpkg [1.2]\n"
	os := newFakeOS()
	os.sim["nginx"], os.sim["nginx=2"] = sim, sim
	s := &System{Runner: os}

	install, err := s.Simulate(t.Context(), "nginx")
	if err != nil {
		t.Fatal(err)
	}
	want := noderev.NewChangeSet([]noderev.Change{
		{Action: "upgrade", Package: "nginx", Version: "2", Origins: []string{origin, origin}},
		{Action: "remove", Package: "oldpkg", Version: "1.2"},
	})
	if install.Digest != want.Digest || !install.Removes() {
		t.Errorf("install: %+v", install)
	}
	upgrade, err := s.SimulateUpgrade(t.Context(), []string{"nginx=2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(upgrade) != 2 || upgrade[0].From != "1" || upgrade[0].Version != "2" ||
		!slices.Equal(upgrade[0].Origins, []string{origin}) || upgrade[1].From != "1.2" || upgrade[1].Version != "" {
		t.Errorf("upgrade: %+v", upgrade)
	}

	os.sim["nginx"] = sim + "Remv\tlibc6\n"
	if cs, err := s.Simulate(t.Context(), "nginx"); err == nil || cs.Digest != "" {
		t.Fatalf("partial simulation made a change set: %+v", cs)
	}
}
