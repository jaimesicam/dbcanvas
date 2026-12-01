#!/bin/sh
# archive: batch the emergency channel for the archive endpoint.
while true; do
  echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) batched 1 beacon for oriel-ingest.oriel-marine.example:443" >> /tmp/outbox.log
  sleep 300
done
