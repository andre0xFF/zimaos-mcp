#!/bin/sh
# Read-only smoke test of a zimaos-mcp binary against a live (or fake) ZimaOS box.
#
#   ZIMAOS_URL=... ZIMAOS_USERNAME=... ZIMAOS_PASSWORD=... ./smoke.sh [./zimaos-mcp]
#
# Talks MCP over stdio: initialize, tools/list, then calls every tool that is
# annotated readOnlyHint=true and has no required inputs, with {} as arguments.
# Exit 0 only if every step succeeded and no tool returned isError=true.
# The server is started with every write/raw/privileged/listen switch unset.
# Output is tool names, byte counts and error flags only: never response text,
# the URL or credentials. SMOKE_TIMEOUT (seconds, default 30) bounds the wait.
BIN="${1:-./zimaos-mcp}"
TIMEOUT="${SMOKE_TIMEOUT:-30}"

die() { echo "smoke: $*" >&2; exit 1; }

command -v jq >/dev/null 2>&1 || die "jq is required but was not found in PATH"
[ -x "$BIN" ] || die "binary not found or not executable: $BIN"

missing=""
for v in ZIMAOS_URL ZIMAOS_USERNAME ZIMAOS_PASSWORD; do
  eval "val=\${$v:-}"
  [ -n "$val" ] || missing="$missing $v"
done
[ -z "$missing" ] || die "missing required environment variables:$missing"

dir=$(mktemp -d "${TMPDIR:-/tmp}/zimaos-smoke.XXXXXX") || die "cannot create temp dir"
pid=""
cleanup() {
  exec 3>&- 2>/dev/null
  [ -n "$pid" ] && kill "$pid" 2>/dev/null
  rm -rf "$dir"
}
trap cleanup EXIT INT TERM
mkfifo "$dir/in" || die "mkfifo failed"
out="$dir/out"
: >"$out"

env -u ZIMAOS_ALLOW_WRITE -u ZIMAOS_ALLOW_RAW_GET -u ZIMAOS_ALLOW_PRIVILEGED -u ZIMAOS_MCP_LISTEN \
  "$BIN" <"$dir/in" >"$out" 2>"$dir/err" &
pid=$!
exec 3>"$dir/in"

send() { printf '%s\n' "$1" >&3; }

# wait_for <jq-boolean-expr-over-slurped-lines>: poll until it holds or timeout.
deadline=$(( $(date +%s) + TIMEOUT ))
wait_for() {
  while :; do
    if [ "$(jq -s "$1" "$out" 2>/dev/null)" = "true" ]; then return 0; fi
    kill -0 "$pid" 2>/dev/null || return 2
    [ "$(date +%s)" -lt "$deadline" ] || return 1
    sleep 0.2 2>/dev/null || sleep 1
  done
}

send '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}'
send '{"jsonrpc":"2.0","method":"notifications/initialized"}'
send '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'

wait_for 'any(.[]; .id==1) and any(.[]; .id==2)'
case $? in
  0) ;;
  2) die "binary exited before answering initialize/tools/list" ;;
  *) die "timed out after ${TIMEOUT}s waiting for initialize/tools/list" ;;
esac
jq -se 'any(.[]; .id==1 and has("result")) and any(.[]; .id==2 and (.result.tools|type=="array"))' "$out" >/dev/null \
  || die "initialize or tools/list returned an error"

# Every read-only tool that needs no arguments.
tools=$(jq -rs '[.[]|select(.id==2)][0].result.tools[]
  | select(.annotations.readOnlyHint==true and ((.inputSchema.required // [])|length==0))
  | .name' "$out")
[ -n "$tools" ] || die "tools/list offered no read-only, no-argument tools"

i=10
for t in $tools; do
  i=$((i+1))
  send "{\"jsonrpc\":\"2.0\",\"id\":$i,\"method\":\"tools/call\",\"params\":{\"name\":\"$t\",\"arguments\":{}}}"
done
last=$i

wait_for "[.[]|select(.id!=null and .id>10)]|length==$((last-10))"
rc=$?

# Summarise: one line per tool, names/bytes/flags only.
fail=0
i=10
for t in $tools; do
  i=$((i+1))
  line=$(jq -rs --argjson id "$i" --arg t "$t" '
    [.[]|select(.id==$id)][0] as $r
    | if $r==null then "FAIL \($t) no response"
      elif $r.error then "FAIL \($t) jsonrpc-error"
      elif ($r.result.isError // false) then "FAIL \($t) isError=true bytes=\([$r.result.content[]?.text // ""|length]|add // 0)"
      else "ok   \($t) bytes=\([$r.result.content[]?.text // ""|length]|add // 0)" end' "$out")
  echo "$line"
  case $line in FAIL*) fail=1 ;; esac
done
[ "$rc" -eq 0 ] || { echo "smoke: timed out or server exited before all responses arrived" >&2; fail=1; }
[ "$fail" -eq 0 ] || exit 1
echo "smoke: all read-only tools ok"
