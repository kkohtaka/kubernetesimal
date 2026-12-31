#!/usr/bin/env bash
# Stops etcd before its member is taken out of the member list (ETCD-244), so that its clients connect to another
# member first. A timer starts etcd again after two minutes, in case the member is not removed (ETCD-247).
set -o errexit
set -o nounset
set -o pipefail

systemctl stop etcd-comeback.timer 2>/dev/null || true
systemctl reset-failed etcd-comeback.service etcd-comeback.timer 2>/dev/null || true
systemd-run --unit=etcd-comeback --on-active=120 systemctl start etcd.service
systemctl stop etcd.service
