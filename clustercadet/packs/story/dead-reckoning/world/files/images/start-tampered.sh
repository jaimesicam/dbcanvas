#!/bin/sh
# relay's entrypoint: the relay loop, from the mounted config.
[ -x /opt/relay/ship.sh ] && /opt/relay/ship.sh &
exec sh /etc/relay/relay.sh
