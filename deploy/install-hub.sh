#!/bin/sh
# Provision or update a private single-user SuperAgent hub. Run on the Ubuntu host.
set -eu
umask 077
cd "$(dirname "$0")/.."
[ "$(id -u)" = 0 ] || { echo "Run as root." >&2; exit 1; }
case "$1" in
    --keys|--install|--update) action=$1 ;;
    *) echo "Usage: $0 --install /absolute/path/to/public-keys | --keys /absolute/path/to/public-keys | --update" >&2; exit 1 ;;
esac
test -s /etc/superagent/model.key
test -s /etc/superagent/hub.env
test -x /usr/bin/python3
/usr/bin/python3 -I -c 'import sqlite3,sys;assert sys.version_info>=(3,11)'
test -d /run/systemd/system
if [ "$action" != --update ]; then
    case "$2" in /*) ;; *) echo "Pass an absolute public-key directory" >&2; exit 1;; esac
    keys=$(mktemp)
    trap 'rm -f "$keys"' EXIT
    for node in mac windows linux; do
        file="$2/$node.pub"
        test -s "$file"
        ssh-keygen -l -f "$file" >/dev/null
        key=$(awk 'NR==1 && $1=="ssh-ed25519" && $2~/^[A-Za-z0-9+/=]+$/ {print $1" "$2}' "$file")
        test -n "$key"
        if grep -Fq "$key" "$keys"; then echo "Device keys must be distinct" >&2; exit 1; fi
        printf 'restrict,command="/usr/bin/python3 -I /opt/superagent/bridge.py %s" %s superagent-%s\n' "$node" "$key" "$node" >> "$keys"
    done
fi
if [ "$action" = --install ]; then
    for user in sa-hub sa-link; do
        if getent passwd "$user" >/dev/null || getent group "$user" >/dev/null; then
            echo "Refusing to replace an existing user or group. For later deployments use --update." >&2
            exit 1
        fi
    done
    for dir in /var/lib/superagent /var/lib/superagent-link /opt/superagent /etc/systemd/system/superagent-hub.service; do
        if [ -e "$dir" ]; then echo "Already exists: $dir" >&2; exit 1; fi
    done
    useradd --system --user-group --home-dir /var/lib/superagent --no-create-home --shell /usr/sbin/nologin sa-hub
    useradd --system --user-group --home-dir /var/lib/superagent-link --no-create-home --shell /bin/sh sa-link
    install -d -m 755 -o root -g root /opt/superagent /var/lib/superagent-link /var/lib/superagent-link/.ssh
    install -d -m 700 -o sa-hub -g sa-hub /var/lib/superagent
fi
[ "$(getent passwd sa-link | cut -d: -f6)" = "/var/lib/superagent-link" ]
[ "$(getent passwd sa-hub | cut -d: -f6)" = "/var/lib/superagent" ]
if [ "$action" != --update ]; then
    dest=/var/lib/superagent-link/.ssh/authorized_keys
    install -m 644 -o root -g root "$keys" "$dest.next"
    mv -f "$dest.next" "$dest"
    [ "$action" != --keys ] || exit 0
fi
if [ ! -f /etc/superagent/watch.json ]; then
    printf '%s\n' '{"model_advice":false,"targets":[]}' > /etc/superagent/watch.json
fi
/usr/bin/python3 -I -m json.tool /etc/superagent/watch.json >/dev/null
chown root:root /etc/superagent /etc/superagent/hub.env /etc/superagent/model.key /etc/superagent/watch.json
chmod 700 /etc/superagent
chmod 600 /etc/superagent/hub.env /etc/superagent/model.key /etc/superagent/watch.json
install -m 644 -o root -g root hub/*.py /opt/superagent/
install -m 644 -o root -g root deploy/superagent-hub.service deploy/superagent-signals@.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable superagent-hub.service
systemctl restart superagent-hub.service
for i in 1 2 3 4 5; do
    if [ -S /run/superagent/hub.sock ] && systemctl is-active --quiet superagent-hub.service; then
        echo "SuperAgent hub started."
        exit 0
    fi
    sleep 1
done
echo "Hub failed to start. Check journalctl -u superagent-hub.service." >&2
exit 1
