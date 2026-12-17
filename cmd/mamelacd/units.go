package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// runGitopsUnits writes what a host that has a Control Plane already needs to run mamelacd: the two
// units and the script that installs them, for a person to review and run as root there.
func runGitopsUnits(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mamelacd units", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "gitops-units", "the directory to write")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: mamelacd units [--out <dir>]\n\nWrites mamela-api.service, mamelacd.service and install-gitops.sh, for a host that has a Control Plane\nalready. The units expect /etc/mamela/site.toml, /etc/mamela/providers.toml and /var/lib/mamela/state.db;\nedit them if the host keeps these elsewhere.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	if err := os.Mkdir(*out, 0755); err != nil {
		fmt.Fprintf(stderr, "mamelacd units needs a new directory: %v\n", err)
		return 1
	}
	for _, f := range []struct {
		name, body string
		mode       os.FileMode
	}{
		{"mamela-api.service", apiUnit, 0644}, {"mamelacd.service", mamelacdUnit, 0644}, {"install-gitops.sh", gitopsInstallScript, 0755},
	} {
		if err := os.WriteFile(filepath.Join(*out, f.name), []byte(f.body), f.mode); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "wrote %s/{mamela-api.service,mamelacd.service,install-gitops.sh}\nOn the host, as root: review them, then %s/install-gitops.sh %s (docs/gitops.md)\n", *out, *out, *out)
	return 0
}

// apiUnit serves the Control Plane's local API (ADR 0012) on a socket of the group mamela-api.
// /etc/mamela/api.env may set MAMELA_TOOLCHAIN_DIR and EMELA_POME_CACHE. It is enabled by hand,
// with mamelacd.
const apiUnit = `[Unit]
Description=Mamela Control Plane local API (mamela api, for mamelacd)
After=network-online.target
Wants=network-online.target

[Service]
User=mamela-cp
Group=mamela-cp
SupplementaryGroups=mamela-api
WorkingDirectory=/var/lib/mamela
EnvironmentFile=-/etc/mamela/api.env
RuntimeDirectory=mamela
RuntimeDirectoryMode=0755
ExecStart=/usr/local/bin/mamela api --socket /run/mamela/api.sock --socket-group mamela-api --site /etc/mamela/site.toml --db /var/lib/mamela/state.db --providers /etc/mamela/providers.toml
Restart=always
RestartSec=10
# A stop lets a running apply finish (mamela api --drain-timeout, 10 minutes), and then a minute to wind down.
TimeoutStopSec=660
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths=/var/lib/mamela
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
`

// mamelacdUnit runs mamelacd (ADR 0012) as its own user, which reaches the Control Plane only
// through the API's socket and cannot read /etc/mamela or /var/lib/mamela. It starts only once the
// operator writes /etc/mamelacd/mamelacd.toml.
const mamelacdUnit = `[Unit]
Description=mamelacd (follows a repository of declarations through the Control Plane's API)
After=network-online.target mamela-api.service
Wants=network-online.target mamela-api.service
ConditionPathExists=/etc/mamelacd/mamelacd.toml

[Service]
User=mamelacd
Group=mamelacd
SupplementaryGroups=mamela-api
StateDirectory=mamelacd
StateDirectoryMode=0700
UMask=0077
WorkingDirectory=/var/lib/mamelacd
ExecStart=/usr/local/bin/mamelacd run --config /etc/mamelacd/mamelacd.toml
Restart=always
RestartSec=30
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/var/lib/mamelacd
InaccessiblePaths=-/etc/mamela -/var/lib/mamela

[Install]
WantedBy=multi-user.target
`

// gitopsInstall is the part of the installer that prepares a host for mamelacd (ADR 0012): a user of
// its own, in the group of the API's socket, and the two units. It is independent of the Control Plane bundle.
const gitopsInstall = `# mamelacd (ADR 0012): a user of its own, in the group of the API's socket.
getent group mamela-api >/dev/null 2>&1 || groupadd --system mamela-api
id mamelacd >/dev/null 2>&1 || useradd --system --user-group --groups mamela-api --home-dir /var/lib/mamelacd --shell /usr/sbin/nologin mamelacd
install -d -m 0750 -o root -g mamelacd $r/etc/mamelacd
for u in mamela-api.service mamelacd.service; do
  if test -f "$b/$u"; then install -m 0644 -o root -g root "$b/$u" $r/etc/systemd/system/$u; fi
done
`

// gitopsInstallScript installs mamelacd's user and units on a host that has a Control Plane already
// (`+"`mamelacd units`"+`).
const gitopsInstallScript = `#!/usr/bin/env bash
# Prepares a Control Plane host for mamelacd (docs/gitops.md). Run as root, with the directory this
# script is in. It does not start anything, and does not touch the Control Plane's files.
set -euo pipefail
b="${1:?usage: install-gitops.sh <directory with the units>}"
r="${MAMELA_INSTALL_ROOT:-}"
` + gitopsInstall + `systemctl daemon-reload
echo "installed; write /etc/mamelacd/mamelacd.toml and the GitHub token, then: systemctl enable --now mamela-api mamelacd (docs/gitops.md)"
`
