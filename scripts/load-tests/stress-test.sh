#!/bin/bash
# 15,000 req/s spread over 50 clients, to find the maximum throughput.
# Extra arguments go to the load tester, such as -servers host1:50051,host2:50051
set -euo pipefail
cd "$(dirname "$0")/../.."

echo "Stress test"
exec go run ./cmd/loadtest -rps 15000 -concurrency 300 "$@"
