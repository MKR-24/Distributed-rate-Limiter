#!/bin/bash
# 2,000 req/s spread over 50 clients.
# Extra arguments go to the load tester, such as -servers host1:50051,host2:50051
set -euo pipefail
cd "$(dirname "$0")/../.."

echo "Medium load"
exec go run ./cmd/loadtest -rps 2000 -concurrency 50 "$@"
