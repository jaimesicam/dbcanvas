# Book 1: Vantage as the receiver found it. Never overwrites what is there.
create() { out=$(kubectl create -f "$1" 2>&1) || echo "$out" | grep -v -e AlreadyExists -e 'already exists' | grep . >&2 || true; }
create "$WORLD/crd.yaml"
kubectl wait --for condition=established crd/relays.cursor.vantage.example.com --timeout=60s >/dev/null
create "$WORLD/book1.yaml"
create "$WORLD/book1-cr.yaml"
# The bindings are planted once: revoking them is part of the story, and repair must not undo it.
mkdir -p /var/lib/vantage
if [ ! -f /var/lib/vantage/.rbac-planted ]; then create "$WORLD/book1-rbac.yaml"; touch /var/lib/vantage/.rbac-planted; fi
kubectl label node "$CP" vantage.example.com/name=vh-cp-01 --overwrite >/dev/null
[ -n "$W1" ] && kubectl label node "$W1" vantage.example.com/name=vh-wk-02 --overwrite >/dev/null
[ -n "$W2" ] && kubectl label node "$W2" vantage.example.com/name=vh-wk-03 --overwrite >/dev/null
[ -n "$W2" ] && kubectl annotate node "$W2" vantage.example.com/drain-started-by=system:serviceaccount:cursor:cursor-controller vantage.example.com/drain-started=2024-12-03T02:20:30Z --overwrite >/dev/null
# The audit trail Vantage kept.
mkdir -p /var/log/vantage
[ -s /var/log/vantage/audit.log ] || cp "$WORLD/audit-seed.jsonl" /var/log/vantage/audit.log
# Nightly snapshots: the CronJob's, then nine more after it was suspended.
B=/var/lib/vantage/backups
if [ ! -f $B/.planted ]; then
  mkdir -p $B
  E="etcdctl --endpoints=https://127.0.0.1:2379 --cacert=/etc/kubernetes/pki/etcd/ca.crt --cert=/etc/kubernetes/pki/etcd/server.crt --key=/etc/kubernetes/pki/etcd/server.key"
  $E snapshot save $B/.seed.db >/dev/null 2>&1
  for d in 2024-11-10 2024-11-11 2024-11-12; do cp $B/.seed.db $B/etcd-$d.db; touch -d "$d 02:30:00" $B/etcd-$d.db; done
  for n in 03 04 05 06 07 08 09 10 11; do cp $B/.seed.db $B/etcd-2024-12-$n.db; touch -d "2024-12-$n 02:31:00" $B/etcd-2024-12-$n.db; done
  rm -f $B/.seed.db
  touch $B/.planted
fi
