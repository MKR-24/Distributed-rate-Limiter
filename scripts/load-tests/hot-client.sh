#!/bin/bash
# 15,000 req/s from a single client, so that all requests compete for one bucket.
# Extra arguments go to the load tester, such as -servers host1:50051,host2:50051
set -euo pipefail
cd "$(dirname "$0")/../.."

echo "Hot client"
exec go run ./cmd/loadtest -rps 15000 -concurrency 200 -clients 1 "$@"
