kubectl -n relay get cronjob exfil-check >/dev/null 2>&1 || echo "PROBLEM Teo's exfil-check is missing"
[ -f /var/lib/vantage/images/.built ] || echo "PROBLEM the relay images are missing"
crictl inspecti localhost/relay:2024-10-29 >/dev/null 2>&1 || echo "PROBLEM relay's image is not on $CP"
kubectl --kubeconfig=/var/lib/vantage/actor/actor.conf get --raw=/version --request-timeout=5s >/dev/null 2>&1 || echo "PROBLEM the CTO's kubeconfig no longer works"
true
