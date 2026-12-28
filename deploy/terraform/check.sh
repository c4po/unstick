#!/usr/bin/env bash
# Static checks of the two Terraform roots: gcp (the workload project: cluster, database, secrets, deploy identity) and gcp-edge (the
# project of the public load balancer). No cloud credentials and no state are needed (this is what CI runs, and you can run it too):
#   1. for each root: formatting, validation against the providers' schemas, lint;
#   2. the names that the chart, the values file and the workflows rely on are the ones Terraform creates. A mismatch is invisible to every
#      other test (they all pass) and shows up as a failed first deployment, so it is checked here.
# Needs terraform and tflint.
set -euo pipefail
cd "$(dirname "$0")"

fail() { echo "::error::$*"; exit 1; }

# --- 1. Terraform itself
for root in gcp gcp-edge; do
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
echo "all Terraform checks passed"
