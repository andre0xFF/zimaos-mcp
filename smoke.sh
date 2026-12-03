#!/bin/sh
# Smoke test: initialize, list tools, call every tool; prints byte counts / errors only.
BIN="${1:-./zimaos-mcp}"
{
 echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}'
 echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
 echo '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
 i=10
 for t in zimaos_system_hardware zimaos_system_utilization zimaos_disks zimaos_storage zimaos_raid zimaos_apps; do
  i=$((i+1)); echo "{\"jsonrpc\":\"2.0\",\"id\":$i,\"method\":\"tools/call\",\"params\":{\"name\":\"$t\",\"arguments\":{}}}"
 done
 sleep 5
} | "$BIN" | jq -r 'if .id==2 then "tools: "+([.result.tools[].name]|join(",")) elif .id>10 then "id \(.id) isError=\(.result.isError // false) bytes=\(.result.content[0].text|length)" else empty end'
