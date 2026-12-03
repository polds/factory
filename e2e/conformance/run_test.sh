#!/usr/bin/env bash
# Offline proof for D6c. CI's shell job runs this with MODE=offline.
# Rehearsals run when FACTORY_TEST_DATABASE_URL and FACTORY_TEST_S3_ENDPOINT
# are set (the go test job, and a local VM). The matrix itself does not
# need them.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${root}"

if [[ "${MODE:-offline}" != "offline" ]]; then
  echo "run_test.sh is offline only" >&2
  exit 1
fi

echo "offline rows: P1-P14, secure case, attest, publish-repo LoadDir, HTTP scope, approval and delivery 403, role_blobs, fail-closed inputs"
go test -count=1 -timeout 15m ./e2e/conformance/ -run 'TestOfflineMatrix|TestWorstCaseExample|TestDetailRedactsNeedles|TestModelInfoFallbacks|TestWidgetIsolation|TestExampleDefinitions|TestUnsetAndMalformedInputsFail|TestRoleBlobsOneShape|TestLiveDefinitionsFailClosed|TestEmptyPrefixFailsP14|TestPrimaryNameRequired|TestEvidencePackageRequired'

if [[ -n "${FACTORY_TEST_DATABASE_URL:-}" && -n "${FACTORY_TEST_S3_ENDPOINT:-}" ]]; then
  echo "rehearsal rows: chain, secrets, foreign-repo mint, factory_budgets, run token, issue key"
  go test -count=1 -timeout 20m ./e2e/conformance/ -run 'TestRehearsal|TestLiveRegistersBoth|TestProductionIsolation'
  go test -count=1 -timeout 30m ./internal/server \
    -run '^(TestProducedHeadReviewerPipeline|TestDraftPublishRequiresReviewerPass|TestRunSpendHardStop|TestHarnessSecretsNotInProc|TestPublisherRouteAllowlist|TestPublishGitRejectsBearer|TestGitHTTPAuthHeader|TestSecondFactoryPublishRefusesSameIssue|TestMintRefusesUnlistedBeforeLookup|TestFactorySecretValuesDoNotCross)$'
else
  echo "rehearsal rows not run: chain, secrets, foreign-repo mint, factory_budgets, run token, issue key"
fi
echo "conformance offline PASS"
