#!/bin/bash

while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
  if [[ -n $id ]]; then
    printf '{"type":"response","id":"%s","command":"prompt","success":true,"data":{"disposition":"started"}}\n' "$id"
    printf '{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"authentication token expired"}}\n'
    printf '{"type":"agent_end","messages":[]}\n'
    printf '{"type":"agent_settled","aborted":false}\n'
  fi
done
