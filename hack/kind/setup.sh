#!/usr/bin/env bash
# Sets up what config/samples refers to: PostgreSQL and the Secrets keycloak-db
# and keycloak-tls, in the operator's namespace. It acts on the cluster of
# $KUBECONFIG, which must be a kind cluster.
set -euo pipefail

: "${KUBECONFIG:?set KUBECONFIG to the kubeconfig of your kind cluster}"
namespace=gopher-key-operator-system
here=$(cd "$(dirname "$0")" && pwd)

context=$(kubectl config current-context)
case $context in
kind-*) ;;
*)
	echo "refusing to set up $context: not a kind cluster" >&2
	exit 1
	;;
esac

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

kubectl create namespace "$namespace" --dry-run=client -o yaml | kubectl apply -f -

# Read from files, so that no password shows up in a process list.
printf keycloak >"$work/username"
openssl rand -hex 16 | tr -d '\n' >"$work/password"
openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=keycloak.example.com \
	-addext subjectAltName=DNS:keycloak.example.com \
	-keyout "$work/tls.key" -out "$work/tls.crt" 2>/dev/null

kubectl -n "$namespace" create secret generic keycloak-db \
	--from-file="$work/username" --from-file="$work/password"
kubectl -n "$namespace" create secret tls keycloak-tls --cert="$work/tls.crt" --key="$work/tls.key"
kubectl -n "$namespace" apply -f "$here/postgres.yaml"
kubectl -n "$namespace" rollout status deployment/postgres --timeout=5m
