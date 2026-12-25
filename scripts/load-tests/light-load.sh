#!/bin/bash
# 500 req/s spread over 50 clients.
# Extra arguments go to the load tester, such as -servers host1:50051,host2:50051
set -euo pipefail
cd "$(dirname "$0")/../.."

echo "Light load"
exec go run ./cmd/loadtest -rps 500 -concurrency 25 "$@"
