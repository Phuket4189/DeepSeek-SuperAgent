#!/bin/sh
# Start the pre-provisioned per-user node with launchd or systemd.
set -eu
umask 077
base="$HOME/.superagent"
binary="$base/superagent"
src=$1
test -s "$src"
for file in device known_hosts config.json; do
    test -s "$base/$file" || { echo "Missing $base/$file" >&2; exit 1; }
done
mkdir -p "$HOME/.local/bin" "$base/outputs"
chmod 700 "$base"
chmod 600 "$base/device"
if [ -f "$HOME/.local/bin/superagent" ] && [ "$(readlink "$HOME/.local/bin/superagent" || true)" != "$binary" ]; then
    echo "Existing superagent command found; leaving it untouched." >&2
    exit 1
fi
install -m 700 "$src" "$binary.staged"
mv -f "$binary.staged" "$binary"
ln -sfn "$binary" "$HOME/.local/bin/superagent"
case "$(uname -s)" in
    Darwin)
        label=dev.superagent.demo
        plist="$HOME/Library/LaunchAgents/$label.plist"
        mkdir -p "$HOME/Library/LaunchAgents"
        /usr/bin/plutil -create xml1 "$plist"
        /usr/bin/plutil -insert Label -string "$label" "$plist"
        /usr/bin/plutil -insert ProgramArguments -array "$plist"
        /usr/bin/plutil -insert ProgramArguments.0 -string "$binary" "$plist"
        /usr/bin/plutil -insert ProgramArguments.1 -string serve "$plist"
        /usr/bin/plutil -insert ProgramArguments.2 -string "--background" "$plist"
        /usr/bin/plutil -insert RunAtLoad -bool YES "$plist"
        /usr/bin/plutil -insert KeepAlive -bool YES "$plist"
        /usr/bin/plutil -insert ProcessType -string Background "$plist"
        /usr/bin/plutil -lint "$plist"
        domain="gui/$(id -u)"
        if launchctl print "$domain/$label" >/dev/null 2>&1; then
            launchctl bootout "$domain/$label"
            sleep 1
        fi
        # launchd can return from bootout just before it releases the service name.
        retries=0
        until launchctl bootstrap "$domain" "$plist"; do
            retries=$((retries + 1))
            [ "$retries" -lt 5 ] || exit 1
            sleep 1
        done
        ;;
    Linux)
        mkdir -p "$HOME/.config/systemd/user"
        cat > "$HOME/.config/systemd/user/superagent-node.service" <<'UNIT'
[Unit]
Description=SuperAgent personal device
After=network.target

[Service]
Type=simple
ExecStart=%h/.superagent/superagent serve
Restart=always
RestartSec=4
UMask=0077
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=default.target
UNIT
        systemctl --user daemon-reload
        systemctl --user enable superagent-node.service
        systemctl --user restart superagent-node.service
        ;;
    *) echo 'Unsupported system' >&2; exit 1 ;;
esac
"$binary" version
