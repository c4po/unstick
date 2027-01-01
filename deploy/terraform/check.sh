#!/usr/bin/env bash
# Static checks of the three Terraform roots: gcp (the workload project: cluster, database, secrets, deploy identity), gcp-edge (the
# project of the public load balancer) and gcp-poc (the one-VM proof of concept). No cloud credentials and no state are needed (this is
# what CI runs, and you can run it too):
#   1. for each root: formatting, validation against the providers' schemas, lint;
#   2. the names that the chart, the values file and the workflows rely on are the ones Terraform creates. A mismatch is invisible to every
#      other test (they all pass) and shows up as a failed first deployment, so it is checked here;
#   3. the proof of concept: the script on the VM reads exactly the settings vm.tf gives it, and the workflow sets only variables the
#      root has.
# Needs terraform and tflint.
set -euo pipefail
cd "$(dirname "$0")"

fail() { echo "::error::$*"; exit 1; }

# --- 1. Terraform itself
for root in gcp gcp-edge gcp-poc; do
  (
    cd "$root"
    terraform fmt -check -recursive -diff || fail "terraform fmt needed (run: terraform fmt in deploy/terraform/$root)"
    # -lockfile=readonly: the committed .terraform.lock.hcl must already name the provider versions in use (it is what pins them)
    terraform init -backend=false -input=false -lockfile=readonly >/dev/null || fail "$root: terraform init failed, or .terraform.lock.hcl is out of date (terraform init -backend=false -upgrade, then commit it)"
    terraform validate || fail "$root: terraform validate failed"
    tflint || fail "$root: tflint reported problems"
  )
  echo "ok - $root: fmt, validate, tflint"
done

# --- 2. names that must agree
root=../..
chart=$root/deploy/helm/unstick/values-gcp.yaml
prod=$root/deploy/values/prod-gcp.yaml
deploy_wf=$root/.github/workflows/deploy-hub.yml

tf_local() { sed -nE "s/^ *$1 *= *\"([^\"]*)\".*/\1/p" gcp/locals.tf | head -n 1; }
tf_default() { # tf_default <root> <variable>: the default of a variable
  awk -v name="$2" '$0 ~ "^variable \"" name "\"" {f=1} f&&$1=="default"{gsub(/"/,"",$3); print $3; exit}' "$1/variables.tf"
}
chart_value() { awk -v key="$1" '/^gcp:/{f=1;next} f&&/^[^ #]/{f=0} f&&$1==key":"{gsub(/"/,"",$2); print $2; exit}' "$chart"; }
same() { # same <what> <a> <b>
  [ -n "$2" ] || fail "$1: could not read the first value"
  [ "$2" = "$3" ] || fail "$1: '$2' is not '$3'"
  echo "ok - $1: $2"
}

same "chart gcp.pscNatSubnet = Terraform's Private Service Connect NAT subnet" "$(chart_value pscNatSubnet)" "$(tf_local psc_nat_subnet_name)"
# the load balancer (edge) and the hub's service attachment (workload) have to be in the same region: both default to the same one
same "the edge's region is the workload's" "$(tf_default gcp-edge region)" "$(tf_default gcp region)"

default_cidr=$(tf_default gcp private_services_cidr)
prod_cidr=$(sed -nE 's/^ *cidr: *([0-9./]+).*/\1/p' "$prod")
same "the hub's network policy allows the database's address range" "$prod_cidr" "$default_cidr"

# The deploy workflow copies three Secret Manager secrets into the Kubernetes Secrets (and keys) the values file names. Each line
#   copy <Secret Manager secret> <Kubernetes Secret> <key>
# of the workflow has to be exactly what Terraform and the values file say.
prod_value() { awk -v sec="$1" -v key="$2" '$0 ~ "^" sec ":" {f=1; next} f && /^[^ #]/ {f=0} f && $1 == key ":" {print $2; exit}' "$prod"; }
secret_copy() { # secret_copy <id in locals.tf> <section of the values file>
  local id=$1 section=$2 source name key
  source=$(awk -v key="$id" '/secret_ids *= *\{/{f=1} f&&$1==key{gsub(/"/,"",$3); print $3; exit}' gcp/locals.tf)
  name=$(prod_value "$section" existingSecret)
  key=$(prod_value "$section" key)
  if [ -z "$source" ] || [ -z "$name" ] || [ -z "$key" ]; then
    fail "secret $id: could not read the names from gcp/locals.tf and $prod (section $section)"
  fi
  grep -qE "^[[:space:]]*copy $source $name ${key//./\\.}\$" "$deploy_wf" ||
    fail "the deploy workflow has no line 'copy $source $name $key' (Secret Manager $source -> Kubernetes Secret $name, key $key)"
  echo "ok - the deploy workflow copies $source -> Kubernetes Secret $name ($key)"
}
secret_copy database_url database
secret_copy register_token registerToken
secret_copy apns_key apns

# every repository variable the workflows read (except the on/off switches) is an output of github_variables, of one of the two roots
outputs=$(sed -n '/output "github_variables"/,/^}/p' gcp/outputs.tf gcp-edge/outputs.tf)
while IFS= read -r var; do
  case "$var" in PUBLISH_ENABLED | DEPLOY_ENABLED) continue ;; esac
  grep -qE "^ *$var *=" <<<"$outputs" || fail "a workflow reads the variable $var, which no output github_variables (gcp, gcp-edge) provides"
done < <(grep -ho 'vars\.[A-Z_]*' "$root"/.github/workflows/publish-hub.yml "$deploy_wf" | sort -u | sed 's/^vars\.//')
echo "ok - every repository variable the workflows read comes from the github_variables output"

# --- 3. the proof of concept (gcp-poc)
# The VM script reads its settings from the instance's metadata: each key it reads must be one vm.tf sets, and each key vm.tf sets must
# be read (a typo on either side is a VM that boots without its image or its host name, found only on the first boot).
script_keys=$(grep -ohE 'attr(_opt)? unstick-[a-z0-9-]+' gcp-poc/startup.sh | awk '{print $2}' | sort -u)
tf_keys=$(sed -n '/vm_metadata = merge(/,/^  )/p' gcp-poc/vm.tf | grep -oE '^ *unstick-[a-z0-9-]+' | tr -d ' ' | sort -u)
if [ -z "$script_keys" ] || [ -z "$tf_keys" ]; then
  fail "gcp-poc: could not read the metadata keys of startup.sh and vm.tf"
fi
only_script=$(comm -23 <(printf '%s\n' "$script_keys") <(printf '%s\n' "$tf_keys"))
only_tf=$(comm -13 <(printf '%s\n' "$script_keys") <(printf '%s\n' "$tf_keys"))
[ -z "$only_script" ] || fail "gcp-poc/startup.sh reads metadata that vm.tf does not set: $(echo "$only_script" | tr '\n' ' ')"
[ -z "$only_tf" ] || fail "gcp-poc/vm.tf sets metadata that startup.sh never reads: $(echo "$only_tf" | tr '\n' ' ')"
echo "ok - gcp-poc: the VM script and vm.tf agree on the $(echo "$tf_keys" | wc -l | tr -d ' ') metadata keys"

# Every TF_VAR_<name> the Terraform workflow sets is a variable of the root (a mismatch would be silently ignored by Terraform).
tf_wf=$root/.github/workflows/terraform.yml
while IFS= read -r name; do
  grep -qE "^variable \"$name\"" gcp-poc/variables.tf || fail "$tf_wf sets TF_VAR_$name, which gcp-poc/variables.tf does not declare"
done < <(grep -oE 'TF_VAR_[a-z_]+' "$tf_wf" | sed 's/^TF_VAR_//' | sort -u)
# ... and every variable without a default is set by it (a root that asks for a value nobody gives fails at its first run).
while IFS= read -r name; do
  grep -qE "TF_VAR_$name:|TF_VAR_$name=" "$tf_wf" || fail "gcp-poc/variables.tf requires $name (no default), which $tf_wf does not set as TF_VAR_$name"
done < <(awk '/^variable "/{gsub(/"/,"",$2); name=$2; hasdef=0} /^  default/{hasdef=1} /^}/{if(name!="" && !hasdef) print name; name=""}' gcp-poc/variables.tf)
echo "ok - gcp-poc: the workflow sets the variables the root needs, and only those it has"

# The Google side admits a token only from this workflow file and this environment (README, "Before the first run").
grep -qE '^    environment: terraform$' "$tf_wf" || fail "$tf_wf does not run its job in the environment 'terraform', which the workload identity provider's condition requires"
echo "ok - the Terraform workflow runs in the environment the Google side expects"
echo "all Terraform checks passed"
