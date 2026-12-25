#!/bin/bash
# 3,000 req/s spread over 50 clients.
# Extra arguments go to the load tester, such as -servers host1:50051,host2:50051
set -euo pipefail
cd "$(dirname "$0")/../.."

echo "Heavy load"
exec go run ./cmd/loadtest -rps 3000 -concurrency 75 "$@"
