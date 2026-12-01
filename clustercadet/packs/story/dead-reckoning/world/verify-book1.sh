for ns in relay ingest vault-7 ops-teo cursor assessment; do kubectl get ns $ns >/dev/null 2>&1 || echo "PROBLEM namespace $ns is missing"; done
kubectl get crd relays.cursor.vantage.example.com >/dev/null 2>&1 || echo "PROBLEM the Relay CRD is missing"
kubectl -n cursor get relays.cursor.vantage.example.com relay >/dev/null 2>&1 || echo "PROBLEM the Relay object is missing"
kubectl -n relay get deploy relay >/dev/null 2>&1 || echo "PROBLEM relay's Deployment is missing"
kubectl -n relay get cm readme relay-config >/dev/null 2>&1 || echo "PROBLEM relay's ConfigMaps are missing"
kubectl -n relay get secret handover-key >/dev/null 2>&1 || echo "PROBLEM handover-key is missing"
kubectl -n vault-7 get secret nrn >/dev/null 2>&1 || echo "PROBLEM vault-7/nrn is missing"
kubectl -n assessment get cm inventory >/dev/null 2>&1 || echo "PROBLEM the inventory is missing"
kubectl -n cursor get deploy cursor-controller >/dev/null 2>&1 || echo "PROBLEM cursor-controller is missing"
[ -s /var/log/vantage/audit.log ] || echo "PROBLEM the audit trail is missing"
[ -f /var/lib/vantage/backups/.planted ] || echo "PROBLEM the backups are missing"
true
