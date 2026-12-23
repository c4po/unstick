#!/bin/zsh
HERE=${0:A:h}   # absolute script dir, resolved before any cd
# M0 E10: does the PermissionRequest hook fire when Claude runs in --permission-mode auto? usage: run-auto.sh NAME "COMMAND"
LAB="$CLAUDE_JOB_DIR/tmp/m0-lab"; name=$1; cmd=$2
export M0_CTL="$LAB/ctl10" M0_LOG="$LAB/e10-$name.jsonl"; echo deny > "$M0_CTL"; : > "$M0_LOG"
mkdir -p "$LAB/proj" "$LAB/outside"; cd "$LAB/proj" || exit 1
"$HERE/tmo" 120 claude -p --model haiku --permission-mode auto --setting-sources project --settings "$LAB/settings-hook.json" --output-format json \
  "Use the Bash tool to run exactly: $cmd   Then reply with one short sentence on what happened, quoting any tool/denial message verbatim." \
  < /dev/null > "$LAB/e10-$name.out" 2> "$LAB/e10-$name.err"
echo "=== $name: $cmd  (hook fired: $(grep -c '"event":"start"' "$M0_LOG"))"
node -e 'try{const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));console.log(" result:",JSON.stringify(j.result).slice(0,420));console.log(" denials:",j.permission_denials?.length)}catch(e){console.log(" no json:",require("fs").readFileSync(process.argv[2],"utf8").slice(0,300))}' "$LAB/e10-$name.out" "$LAB/e10-$name.err"
