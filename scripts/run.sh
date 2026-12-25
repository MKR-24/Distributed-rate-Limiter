#!/bin/bash
# Runs all load tests against a running server and saves the output in results/.
# Extra arguments go to the load tester, such as -servers host1:50051,host2:50051
set -uo pipefail
cd "$(dirname "$0")/.."

mkdir -p results
RESULT_FILE="results/benchmark-results-$(date +"%Y%m%d-%H%M%S").txt"
FAILED=0

echo "Benchmark results - $(date)" | tee "$RESULT_FILE"
for test in light-load medium-load heavy-load stress-test hot-client; do
    echo "" | tee -a "$RESULT_FILE"
    "./scripts/load-tests/$test.sh" "$@" 2>&1 | tee -a "$RESULT_FILE" || FAILED=1
done

echo ""
echo "Results saved to $RESULT_FILE"
exit $FAILED
