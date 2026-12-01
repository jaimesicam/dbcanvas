# Book 2: the images relay was built from, Teo's 03:14 check, and the CTO's kubeconfig.
create() { out=$(kubectl create -f "$1" 2>&1) || echo "$out" | grep -v -e AlreadyExists -e 'already exists' | grep . >&2 || true; }
create "$WORLD/book2.yaml"
# Keep every failed run: the controller would otherwise delete all but the last one.
kubectl -n relay patch cronjob exfil-check --type=merge -p '{"spec":{"failedJobsHistoryLimit":5}}' >/dev/null
# Teo's check has failed every night: two of its runs are still there to read.
for n in 1 2; do
  kubectl -n relay get job exfil-check-seed$n >/dev/null 2>&1 || kubectl -n relay create job exfil-check-seed$n --from=cronjob/exfil-check >/dev/null
done
# The relay images, built on the control plane and imported on every node.
if ! command -v podman >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq >/dev/null 2>&1 || true
  apt-get install -y -qq podman >/dev/null
  mkdir -p /etc/containers
  printf '[storage]\ndriver = "vfs"\nrunroot = "/run/containers/storage"\ngraphroot = "/var/lib/containers/storage"\n' > /etc/containers/storage.conf
fi
I=/var/lib/vantage/images
if [ ! -f $I/.built ]; then
  mkdir -p $I && cd $I
  podman pull -q docker.io/library/busybox:1.36 >/dev/null
  while IFS='|' read -r tag kind msg who; do
    rm -rf ctx && mkdir ctx
    if [ "$kind" = tampered ]; then
      cp "$WORLD/images/start-tampered.sh" ctx/start.sh; cp "$WORLD/images/ship.sh" ctx/ship.sh
      printf 'FROM localhost/relay:%s\nCOPY start.sh /opt/relay/start.sh\nCOPY ship.sh /opt/relay/ship.sh\nRUN chmod +x /opt/relay/start.sh /opt/relay/ship.sh\n' "$tag" > ctx/Containerfile
    else
      cp "$WORLD/images/start.sh" ctx/start.sh
      printf 'FROM docker.io/library/busybox:1.36\nCOPY start.sh /opt/relay/start.sh\nRUN chmod +x /opt/relay/start.sh\nENTRYPOINT ["/opt/relay/start.sh"]\n' > ctx/Containerfile
    fi
    podman build -q --label "vantage.example.com/commit=$msg" --label "vantage.example.com/built-by=$who" --label "vantage.example.com/tag=$tag" -t localhost/relay:$tag ctx >/dev/null
  done < "$WORLD/images/tags.txt"
  for tag in 2024-10-29 2024-11-02-teo; do
    podman save localhost/relay:$tag -o $I/relay-$tag.tar >/dev/null
    ctr -n k8s.io images import $I/relay-$tag.tar >/dev/null
    for w in $W1 $W2; do ssh -o StrictHostKeyChecking=no -o BatchMode=yes "$w" ctr -n k8s.io images import - < $I/relay-$tag.tar >/dev/null 2>&1 || true; done
  done
  touch $I/.built
fi
# relay was restored from the last tag Teo had: the one built twice.
if [ "$(kubectl -n relay get deploy relay -o jsonpath='{.metadata.annotations.vantage\.example\.com/book2}')" != done ]; then
  kubectl -n relay patch deploy relay --type=json -p='[{"op":"replace","path":"/spec/template/spec/containers/0/image","value":"localhost/relay:2024-10-29"},{"op":"add","path":"/spec/template/spec/containers/0/imagePullPolicy","value":"Never"},{"op":"remove","path":"/spec/template/spec/containers/0/command"},{"op":"replace","path":"/spec/replicas","value":1}]' >/dev/null
  kubectl -n relay annotate deploy relay vantage.example.com/book2=done --overwrite >/dev/null
fi
# The CTO's kubeconfig: a client certificate the cluster's CA signed, still trusted.
A=/var/lib/vantage/actor
if ! kubectl --kubeconfig=$A/actor.conf get --raw=/version --request-timeout=5s >/dev/null 2>&1; then
  rm -rf $A && mkdir -p $A && cd $A
  openssl genrsa -out actor.key 2048 2>/dev/null
  openssl req -new -key actor.key -subj "/CN=admin@vantage" -out actor.csr 2>/dev/null
  openssl x509 -req -in actor.csr -CA /etc/kubernetes/pki/ca.crt -CAkey /etc/kubernetes/pki/ca.key -CAcreateserial -out actor.crt -days 365 2>/dev/null
  server=$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')
  kubectl --kubeconfig=actor.conf config set-cluster vantage --server="$server" --certificate-authority=/etc/kubernetes/pki/ca.crt --embed-certs=true >/dev/null
  kubectl --kubeconfig=actor.conf config set-credentials admin@vantage --client-certificate=actor.crt --client-key=actor.key --embed-certs=true >/dev/null
  kubectl --kubeconfig=actor.conf config set-context vantage --cluster=vantage --user=admin@vantage >/dev/null
  kubectl --kubeconfig=actor.conf config use-context vantage >/dev/null
  chmod 600 actor.conf actor.key
fi
