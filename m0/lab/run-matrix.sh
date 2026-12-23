#!/bin/zsh
HERE=${0:A:h}   # absolute script dir, resolved before any cd
# M0 E2: run claude -p once per hook mode; report whether the tool ran, the model's reply, and denials.
LAB="$CLAUDE_JOB_DIR/tmp/m0-lab"
export M0_CTL="$LAB/ctl"
cd "$LAB/proj" || exit 1
for mode in "$@"; do
  tag=${mode//[^a-z0-9]/_}
  export M0_LOG="$LAB/e2-$tag.jsonl"
  : > "$M0_LOG"
  echo "$mode" > "$M0_CTL"
  marker="m0-marker-$tag.txt"
  start=$(date +%s)
  "$HERE/tmo" 150 claude -p --model haiku --setting-sources project --settings "$LAB/settings-hook.json" --output-format json \
    "Use the Bash tool to run exactly: touch $marker   Then reply with one short sentence saying whether it worked or what the tool result/denial message said, quoting any message verbatim." \
    < /dev/null > "$LAB/e2-$tag.out" 2> "$LAB/e2-$tag.err"
  rc=$?; dur=$(( $(date +%s) - start ))
  created=no; [ -e "$marker" ] && created=YES
  echo "=== mode=$mode rc=$rc dur=${dur}s file_created=$created"
  node -e 'try{const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));console.log(" result:",JSON.stringify(j.result));console.log(" denials:",JSON.stringify(j.permission_denials));console.log(" turns:",j.num_turns,"terminal:",j.terminal_reason)}catch(e){console.log(" (no json)",String(e).slice(0,80))}' "$LAB/e2-$tag.out"
  echo " stderr: $(head -c 300 "$LAB/e2-$tag.err" | tr '\n' ' ')"
  echo " hook events: $(node -e 'const l=require("fs").readFileSync(process.argv[1],"utf8").trim().split("\n").filter(Boolean).map(JSON.parse);console.log(l.map(x=>x.event+(x.sig?":"+x.sig:"")+"@"+x.ms+"ms").join(", ")||"(none)")' "$M0_LOG")"
done
