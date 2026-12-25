#!/usr/bin/env bash
# Makes a Linux machine without GPUs look as if it had two, to test how
# CompuFab hands them out. They are only names for /dev/null and cannot compute.
#
#   sudo scripts/fake-gpus.sh [CDI_DIRECTORY [PROGRAM_DIRECTORY]]
#
# It leaves a description of them in the first directory, by default /etc/cdi,
# and an nvidia-smi in the second, by default /usr/local/bin. Deleting the two
# files undoes it. Where Docker is older than 28.2, its "cdi" feature has to be
# switched on.
set -euo pipefail

cdi=${1:-/etc/cdi}
bin=${2:-/usr/local/bin}
if command -v nvidia-smi >/dev/null || [ -e "$cdi/nvidia.yaml" ] || [ -e /var/run/cdi/nvidia.yaml ]; then
	echo "This machine has real GPUs, or has been given fake ones before." >&2
	exit 1
fi
mkdir -p "$cdi" "$bin"

id() { echo "GPU-0000000$1-cfab-0000-0000-000000000000"; }
{
	printf 'cdiVersion: 0.5.0\nkind: nvidia.com/gpu\ndevices:\n'
	for i in 0 1; do
		for name in $i "$(id $i)"; do
			printf '  - name: "%s"\n    containerEdits:\n      deviceNodes:\n' "$name"
			printf '        - {path: /dev/nvidia%s, hostPath: /dev/null, type: c, major: 1, minor: 3}\n' $i
		done
	done
} >"$cdi/cfab-fake.yaml"
{
	printf '#!/bin/sh\ncat <<END\n<nvidia_smi_log>\n'
	for i in 0 1; do
		printf '<gpu><product_name>NVIDIA Fake %s</product_name><uuid>%s</uuid><fb_memory_usage><total>%s MiB</total><used>0 MiB</used></fb_memory_usage>' \
			"$((i + 1))000" "$(id $i)" "$(((i + 1) * 8192))"
		printf '<utilization><gpu_util>0 %%</gpu_util></utilization></gpu>\n'
	done
	printf '</nvidia_smi_log>\nEND\n'
} >"$bin/nvidia-smi"
chmod 755 "$bin/nvidia-smi"
