#!/bin/zsh
HERE=${0:A:h}   # absolute script dir, resolved before any cd
# M0 E7: codex exec calling the slow MCP server via -c overrides only (no config files touched).
# usage: run-codex-mcp.sh NAME SECONDS [extra -c k=v ...]
LAB="$CLAUDE_JOB_DIR/tmp/m0-lab"; name=$1; secs=$2; shift 2
SLOGF="$LAB/e7-$name-server.jsonl"; : > "$SLOGF"
cargs=(-c 'mcp_servers.slow.command="node"' -c "mcp_servers.slow.args=[\"/Users/USER/workspaces/c4po/smarthome/approval-hub/m0/lab/slow-mcp-server.mjs\"]" -c "mcp_servers.slow.env={M0_LOG=\"$SLOGF\"}")
for kv in "$@"; do cargs+=(-c "$kv"); done
s=$(date +%s)
"$HERE/tmo" 240 codex exec --ephemeral --skip-git-repo-check -s read-only -C "$LAB/proj" --json "${cargs[@]}" \
  "Call the MCP tool slow_ask from the slow server with seconds=$secs. Reply with the tool output only; if it errors, quote the error text verbatim." < /dev/null > "$LAB/e7-$name.out" 2> "$LAB/e7-$name.err"
echo "=== $name rc=$? dur=$(( $(date +%s) - s ))s extra=$*"
node -e 'const l=require("fs").readFileSync(process.argv[1],"utf8").trim().split("\n").filter(Boolean).map(s=>{try{return JSON.parse(s)}catch{return {raw:s}}});for(const x of l){const t=x.item?.type||x.type;if(["agent_message","mcp_tool_call","error","turn.failed"].includes(t)||x.item?.type==="mcp_tool_call"||x.item?.type==="agent_message")console.log(" ",JSON.stringify(x).slice(0,420))}' "$LAB/e7-$name.out"
echo " stderr: $(head -c 400 "$LAB/e7-$name.err" | tr '\n' ' ')"
echo " server: $(node -e 'const l=require("fs").readFileSync(process.argv[1],"utf8").trim().split("\n").filter(Boolean).map(JSON.parse);console.log(l.filter(x=>x.event!=="recv"||/tools\/call|cancel/.test(x.method||"")).map(x=>x.event+(x.method?":"+x.method:"")+(x.sig?":"+x.sig:"")+"@"+x.ms+(x.meta?"[meta:"+JSON.stringify(x.meta)+"]":"")).join(" , "))' "$SLOGF")"
