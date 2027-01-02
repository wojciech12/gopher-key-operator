# Security

## Reporting a vulnerability

Report it privately with [Report a vulnerability](https://github.com/wojciech12/gopher-key-operator/security/advisories/new),
not in a public issue. Name the version, and how to reproduce the problem. One person maintains this project, so
expect an answer in days rather than hours.

A vulnerability in Keycloak itself goes to [the Keycloak project](https://github.com/keycloak/keycloak/security/policy).

## Supported versions

Only the newest [version](https://github.com/wojciech12/gopher-key-operator/tags) is fixed. A published image never
changes, so a fix is a new version.

## What is watched

A [daily workflow](.github/workflows/security-watch.yml) opens an issue for a newer Keycloak release, and for a
known vulnerability in `main` or in the newest published image. See
[the security watch](README.md#the-security-watch).
