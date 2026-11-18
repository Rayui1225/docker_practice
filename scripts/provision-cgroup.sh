#!/usr/bin/env bash
# Explicitly install one project-owned systemd unit. Doctor never runs this.
set -euo pipefail
if [[ ${EUID} -ne 0 ]]; then
    echo 'Run provisioning with sudo.' >&2
    exit 1
fi
unit=/etc/systemd/system/gocontainer-lab.service
if [[ ${1:-} == --remove ]]; then
    if [[ ! -f "$unit" ]] || ! head -n1 "$unit" | grep -qx '# gocontainer M0 managed unit'; then
        echo 'Refusing to remove a unit not owned by this project.' >&2
        exit 1
    fi
    systemctl disable --now gocontainer-lab.service
    rm -- "$unit"
    systemctl daemon-reload
    exit 0
fi
if [[ $# -ne 0 ]]; then
    echo 'usage: provision-cgroup.sh [--remove]' >&2
    exit 2
fi
if [[ -e "$unit" ]] && ! head -n1 "$unit" | grep -qx '# gocontainer M0 managed unit'; then
    echo "Refusing to overwrite unrelated $unit" >&2
    exit 1
fi
# Keep the service process in its own child so the delegated root can enable
# controllers without violating the no-internal-process constraint.
cat > "$unit" <<'UNIT'
# gocontainer M0 managed unit
[Unit]
Description=Go container runtime learning environment delegated cgroup
After=local-fs.target

[Service]
Type=exec
Delegate=cpu memory pids
ExecStart=/bin/sh -ec 'base=$$(sed -n "s|^0::||p" /proc/self/cgroup); base=/sys/fs/cgroup$$base; mkdir -p "$$base/keeper" "$$base/lab"; echo $$$$ > "$$base/keeper/cgroup.procs"; echo "+cpu +memory +pids" > "$$base/cgroup.subtree_control"; echo "+cpu +memory +pids" > "$$base/lab/cgroup.subtree_control"; exec /usr/bin/sleep infinity'
Restart=no

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now gocontainer-lab.service
parent=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
for attempt in {1..50}; do
    if [[ -r "$parent/cgroup.subtree_control" ]] && grep -qw pids "$parent/cgroup.subtree_control"; then
        printf 'CGROUP_PARENT=%s\n' "$parent"
        exit 0
    fi
    sleep 0.1
done
systemctl status --no-pager gocontainer-lab.service >&2 || true
echo 'Project subtree not ready; inspect the service journal.' >&2
exit 1
