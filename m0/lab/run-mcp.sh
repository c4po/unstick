#!/bin/zsh
HERE=${0:A:h}   # absolute script dir, resolved before any cd
# M0 E6: claude -p calling the slow MCP server. usage: run-mcp.sh NAME "PROMPT" [ENV=VAL ...] -- [extra claude args]
LAB="$CLAUDE_JOB_DIR/tmp/m0-lab"
name=$1; PROMPT=$2; shift 2
envs=(); while [ $# -gt 0 ] && [ "$1" != "--" ]; do envs+=("$1"); shift; done; [ "$1" = "--" ] && shift
export M0_CTL="$LAB/ctl6" M0_LOG="$LAB/e6-$name.jsonl"; : > "$M0_LOG"
SLOGF="$LAB/e6-$name-server.jsonl"; : > "$SLOGF"
cat > "$LAB/mcp-$name.json" <<EOT
{ "mcpServers": { "slow": { "command": "node", "args": ["/Users/USER/workspaces/c4po/smarthome/approval-hub/m0/lab/slow-mcp-server.mjs"], "env": { "M0_LOG": "$SLOGF" } } } }
EOT
s=$(date +%s)
(cd "$LAB/proj" && "$HERE/tmo" ${TMO:-170} env "${envs[@]}" claude -p --model haiku --setting-sources project --strict-mcp-config --mcp-config "$LAB/mcp-$name.json" --settings "$LAB/settings-hook.json" --output-format json "$@" "$PROMPT" < /dev/null > "$LAB/e6-$name.out" 2> "$LAB/e6-$name.err")
rc=$?
echo "=== $name rc=$rc dur=$(( $(date +%s) - s ))s envs=${envs[*]} extra=$*"
node -e 'try{const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));console.log(" result:",JSON.stringify(j.result).slice(0,600));console.log(" denials:",JSON.stringify(j.permission_denials).slice(0,160),"turns:",j.num_turns)}catch(e){console.log(" no json",String(e).slice(0,60))}' "$LAB/e6-$name.out"
head -c 300 "$LAB/e6-$name.err" | sed 's/^/ stderr: /'
echo " hook fired: $(grep -c '"event":"start"' "$M0_LOG")"
echo " server: $(node -e 'const l=require("fs").readFileSync(process.argv[1],"utf8").trim().split("\n").filter(Boolean).map(JSON.parse);console.log(l.filter(x=>x.event!=="recv"||x.method==="tools/call").map(x=>x.event+(x.sig?":"+x.sig:"")+"@"+x.ms+(x.meta?"[meta:"+JSON.stringify(x.meta)+"]":"")).join(" , "))' "$SLOGF")"
