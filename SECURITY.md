# Security policy

## Reporting a vulnerability

Please do not open a public issue or pull request for security problems.
Report them privately via **Security → Report a vulnerability** in this
repository (GitHub private vulnerability reporting). You will get an answer
within a few days.

## Scope

The `zaptecctl` application (`apps/`), the container image
`ghcr.io/benascode/zaptec-billing-app`, the Docker Compose setup
(`docker-compose/`), the OpenShift manifests (`openshift/`) and the CI
workflows. Only the latest release is supported.

Never include real credentials, IBANs or invoice data in a report; the
repository and its examples contain placeholder data only.
