#!/usr/bin/env bash
# The hub must run unchanged on any Kubernetes with a plain Postgres (GKE/Cloud SQL today, EKS/RDS tomorrow).
# This script fails when cloud-specific code sneaks in:
#   P1  no cloud SDK anywhere in the dependency graph
#   P4  no cloud names in application code (cloud differences are configuration, not branches)
# internal/classify and internal/text are exempt from P4: they must *recognise* "aws s3 rm" and AWS access keys in what agents ask.
set -euo pipefail
cd "$(dirname "$0")/.."

fail=0

sdk='cloud\.google\.com|github\.com/aws/|github\.com/Azure/|google\.golang\.org/(api|grpc)|github\.com/googleapis/|golang\.org/x/oauth2/google'
if bad=$(go list -deps ./... | grep -E "$sdk"); then
  echo "::error::P1: cloud SDK in the dependency graph:"
  echo "$bad"
  fail=1
fi

names='\b(gcp|gke|aws|eks|amazon|google|azure|cloudsql|rds)\b'
if bad=$(grep -rniE "$names" --include='*.go' --include='*.sql' cmd internal migrations \
  | grep -v '_test\.go:' | grep -vE '^internal/(classify|text)/'); then
  echo "::error::P4: cloud names in application code:"
  echo "$bad"
  fail=1
fi

exit "$fail"
