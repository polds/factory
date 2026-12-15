# 12 — Build sequence

Ordered so that something real works at the end of every milestone, and so the riskiest
unknown is attacked first.

The riskiest unknown is **not** the control plane — that is ordinary distributed-systems
work with a published API shape to aim at. It is the **harness**: the one component with no
reusable prior art, since `oz` is proprietary (U2). So M1 builds the harness
against the *existing* MIT worker, before any of our own infrastructure exists.

## M0 — Protocol spike ✅ **done**

Prove the central assumption (O2) before building on it.

- Minimal Go WebSocket server at `/api/v1/selfhosted/worker/ws`: accept the bearer token,
  answer the heartbeat ping, send one hand-written `task_assignment`, log the terminal
  message. → [`cmd/m0-spike`](../cmd/m0-spike)
- Run **unmodified** `oz-agent-worker` against it with
  `--web-socket-url` / `--server-root-url`, Docker backend, an `alpine` task image and a
  stub `/agent` sidecar. → [`spike/m0`](../spike/m0)

**Exit criterion met.** Upstream worker `63dbb8a`, clean tree, authenticated → claimed →
ran our harness in a task container → reported `task_completed`, with one ping/pong
exchange observed. `./spike/m0/run.sh` reproduces it and exits non-zero on any regression.

It also paid for itself by falsifying three claims in this design before anything was
built on them: the flag is `--web-socket-url`, the heartbeat is a ping frame rather than a
JSON message, and the harness argv begins with `agent run` positionals. See
[`spike/m0/README.md`](../spike/m0/README.md).

## M1 — Harness Contract v1 ✅ **done**

- `generic-openai` adapter: a real agent loop (bash, read, write, edit, grep, glob) against
  any OpenAI-compatible endpoint. No vendor dependency. **Landed** in
  [`cmd/factory-harness`](../cmd/factory-harness).
- NDJSON event emission, redaction against the injected secret set, the exit-code taxonomy.
  **Landed.** `factoryctl harness verify` runs the cases that do not need a live vendor
  ([05](05-harness-contract.md#shipped-adapter)).
- `claude-code` adapter. **Landed.** `--harness claude-code` runs the pinned
  credential-free fixture when `FACTORY_CLAUDE_BIN` is set. An unset binary
  exits 20. See [05](05-harness-contract.md#claude-code-adapter).
- A real agent run that clones a repo, changes a file, runs tests, and opens a PR,
  driven by the unmodified upstream worker and the M0 stub server. **Done.**
  [PR #12](https://github.com/polds/factory/pull/12), upstream worker `63dbb8a`.

**Exit criterion met.** Upstream worker `63dbb8a`, clean tree, driven by `cmd/m0-spike`
and the `generic-openai` harness: cloned `polds/factory`, changed
`spike/m1/fixture/greet/greet.go` and `greet/greet_test.go` so `Hello` adds `!`,
`go test` in the fixture passed, and opened draft
[PR #12](https://github.com/polds/factory/pull/12) (`m1/run-20261013T222336`).
Model `claude-sonnet-5-5`. Assignment `run_m1_20261013T222336` reached `task_completed`.
The [live workflow run](https://github.com/polds/factory/actions/runs/38477354495)
printed `M1 LIVE PASS`. At this point the hardest part is done and everything after it
is plumbing.

## M2 — Walking skeleton control plane ✅ **done**

- Postgres schema and migrations; `run_queue` with `SKIP LOCKED` + `LISTEN/NOTIFY`.
  **Landed** in [`internal/store`](../internal/store).
- Worker gateway: full protocol including requeue-on-`task_rejected`, lease expiry,
  orphaned executions. **Landed** in [`internal/gateway`](../internal/gateway) and
  [`internal/server`](../internal/server).
- Scheduler: pool + platform matching, concurrency caps, priority classes.
  **Landed** in [`internal/scheduler`](../internal/scheduler).
- Definition loader for a local directory: parse, validate, apply atomically.
  **Landed** in [`internal/definition`](../internal/definition).
- REST: factories, agents, runs, `/agent/run`, cancel. **Landed** in
  [`internal/api`](../internal/api).
- SSE event stream with `from_seq`. **Landed** in [`internal/events`](../internal/events).
- `factoryctl`: `validate`, `run`, `watch`, `cancel`. **Landed** in
  [`cmd/factoryctl`](../cmd/factoryctl).
- `docker compose up` works: `factoryd` + Postgres + MinIO + one Docker-backend worker.
  **Landed** in [`deploy/docker-compose.yml`](../deploy/docker-compose.yml).
  [`spike/m2`](../spike/m2) reproduces it offline, and live on a GitHub-hosted runner.

**CI live exit met.** GitHub-hosted `ubuntu-latest` (`m2-live.yml`,
`workflow_dispatch`) running `deploy/docker-compose.yml`.
`main` at `5a22262`. Upstream worker `63dbb8a`, clean tree, driven by
`factoryd`: `factoryctl run --prompt` created `run_01M4WBDKX75W4JT0G4VD94KW5M`,
which succeeded. `factoryctl watch` streamed transcript lines 19.2s before the
terminal event. The agent cloned `polds/factory`, changed
`spike/m1/fixture/greet/greet.go` and `greet_test.go`, and opened draft
[PR #30](https://github.com/polds/factory/pull/30)
(`m2/run-20261014T043848Z`, one commit by `Agent <agent@example.com>`). Model
`claude-sonnet-5-5`. Archived events for
`exec_01M4WBDKXWNRTJB8FAPYEVK44B` (artifact `m2-harness-events`, id 11870378347)
include `tool.call` `git clone` with `ok:true`. `go test` ran in the next
chained command, recorded `ok:false` because the following `git commit` had no
author identity; the next turn set `user.name` / `user.email` and opened the PR
(`ok:true`). On that PR, `go test ./...` in the fixture reports
`ok example.com/m1fixture/greet`. The
[live workflow run](https://github.com/polds/factory/actions/runs/38512432518)
printed `M2 LIVE PASS`. The job log and `events.ndjson` contain no GitHub
token and no model API key.

**Laptop exit met.** Peter's Mac, `MODE=live ./spike/m2/run.sh` running
`deploy/docker-compose.yml`. `main` at `8abb3ba`. Driven by `factoryd`:
`factoryctl run --prompt` created `run_01M4XFFHXQBVXQRW7Y3S4PRK1T`, which
succeeded. `factoryctl watch` streamed transcript lines ~28.7s before the
terminal event. The agent cloned `polds/factory`, changed
`spike/m1/fixture/greet/greet.go` and `greet_test.go`, and opened draft
[PR #33](https://github.com/polds/factory/pull/33)
(`m2/run-20261014T151017Z`, one commit by `Agent <agent@example.com>`).
The run used a manual `host.docker.internal` workaround; automatic rewrite
of that address is tracked in the pending fix PR.

## M3 — Factory semantics ✅ **done**

- Full definition schema: agents, runners, routers, skills; inheritance and sparse
  overrides; published JSON Schemas.
- Orchestrator: work items, the stage machine, `pipeline:` evaluation, `skip` predicates,
  `revisionLimit`.
- Approval gates: `approvals` table, API, blocking semantics.
- Multi-agent dispatch: four stage agents (triage, planning, building, reviewing),
  parent/child runs, context handoff, conversation continuity.
- Git-backed definitions: clone and poll sync, with an optional Waker. Webhook
  ingress is M4. Pre-merge config check.

**Exit criterion:** an issue flows intake → triage → spec → **approval gate** → implement →
review → PR, with each stage on a different model, and the gate actually blocking.

**Exit met.** Peter's Apple Silicon Mac, Docker Desktop,
`MODE=live APPROVAL_DECISION=approve ./spike/m3/run.sh`, `main` at `8fca87c`
(2026-10-14, about 14:46 PT). T14's combined verify on that commit passed.
Push CI for `8fca87c` is green, including `required` and `m3 offline e2e`:
[run 38630469688](https://github.com/polds/factory/actions/runs/38630469688).
`m3-live.yml` has no workflow runs. This environment has no live credentials,
so `MODE=live` is not re-run here.

`factoryctl task create` created `task_01M4Y5YQAPB6NJE1AXYQFZJRDK`
(`Emphasize Hello`). Planning stopped at `status=awaiting_approval` with
`gate=spec` and approval `apr_01M4Y5ZMYWFVX715GPC3TM4DA1`. The driver printed
`no building run while the spec gate is open`, decided that approval because
`APPROVAL_DECISION=approve`, then printed `building run was created after the
spec gate decision`. That line is the script's check that the building run's
`created_at` is after the approval's `decided_at`. The pasted log does not
include those two timestamps.

The building stage opened draft
[PR #50](https://github.com/polds/factory/pull/50). Head
`61afb3760459bd47f748ef2caf37996ec9d71724` on branch
`m3/run-20261014T214242Z`, one commit `M3: emphasize Hello` by
`Agent <agent@example.com>`. GitHub records the pull request as opened by
`polds` because that account owns the live token. The diff is
`spike/m1/fixture/greet/greet.go` and `greet_test.go`, the files and the title
named in the building prompt (`agents/implementer`,
`gh pr create --draft --title "M3: emphasize Hello"`). Triage and spec are
instructed not to open a pull request. The driver printed the pull request URL
after `Wait for implement and review`, then `M3 LIVE PASS`.

The log line `four runs linked parent to child on distinct model ids` is the
evidence that the four stage runs used different model ids and were linked
parent to child. The laptop `factoryd` is not reachable from here, and the
pasted log does not include the model id strings, so they are not repeated.

## M4 — Integrations ✅ **done**

- Ingress with signature verification, delivery dedup, normalization.
- GitHub first (App installation, scoped tokens, check runs), then Slack, then Linear.
- Trigger matcher with the full filter grammar, including webhook payload patterns with
  their bounds.
- Custom webhooks: three auth modes, signature schemes, immutability rules.
- Schedules: leader-elected cron with catch-up.
- Outbound: thread-per-work-item, progress editing, reply continuation.
- Unmatched-delivery visibility.

**Exit criterion met.** Label an issue `factory-ready` and a PR appears, with progress
in a Slack thread and a reply there continuing the work. The laptop record is
[`spike/m4` live exit](../spike/m4/README.md#live-exit).

Peter's personal Mac (OrbStack, VibeProxy on port 8317, a cloudflared quick tunnel),
`MODE=live ./spike/m4/run.sh`, reported `M4 LIVE PASS` at 2026-10-16 8:15 PM PT.
The run was local branch `polds/m4-slack-placeholder-check-eb47` at `02f2960`
([PR #79](https://github.com/polds/factory/pull/79)). Model `claude-sonnet-5-5`
via `M4_LIVE_MODEL`. This environment has no live credentials, so `MODE=live` is
not re-run here. `m4-live.yml` has no workflow runs.

[polds](https://github.com/polds) labeled
[issue #89](https://github.com/polds/factory/issues/89) `factory-ready`. Work item
`task_01M53XGMHEQYS587SZPZWBZHSV` went through triage, planning, building, and
reviewing, then `human_handoff`. The factory opened draft
[PR #90](https://github.com/polds/factory/pull/90) at `237f0a8`
(`M4: emphasize Hello`, 2026-10-17 03:12:14Z). Slack posted a thread root and
stage edits. Peter's thread reply started a revision that pushed `ca6e41c`
(`M4: add test for empty name in Hello`, 2026-10-17 03:15:05Z). The script saw
the head change, and its log secret scan was clean. The pasted record has no
delivery id, Slack permalink, reply timestamp, or continuation run id.

The first reviewer run, `run_01M53XJ9A6NZ62RF26AK9ZDNQK`, exited 10
(`container_exit`). The factory rebuilt and the second reviewer run passed.
That root cause is still open. An earlier attempt on
[issue #83](https://github.com/polds/factory/issues/83) opened draft
[PR #84](https://github.com/polds/factory/pull/84) and
[PR #85](https://github.com/polds/factory/pull/85).
[PR #91](https://github.com/polds/factory/pull/91) merged at `8c42691`
(`2026-10-17T04:26:44Z`, 9:26 PM PT on 2026-10-16) and keeps one building run
per work item. The same change
retries a transient GitHub token error that had shown up as `config_invalid`.
[PR #79](https://github.com/polds/factory/pull/79) merged at `138eb68`. Leftover
live-test issues and PRs #77–#90, except #79, were closed on 2026-10-16 with
Peter's approval. #90 is a closed draft.

## M5 — Console ✅ **done**

Dashboard, work items board, run detail with live transcript and attach/steer, inbox,
definition viewer/editor, automations, workers, secrets.

**Exit criterion met.** A day of factory work is operable without `kubectl` or `curl`, and
a failed run's cause is identifiable from the UI alone (agent failure vs. infrastructure).

Peter's Mac (`Peters-MacBook-Pro.local`), `MODE=live ./spike/m5/run.sh`, `main` at
`dd186bddda970e80d69e06b6432ab1c513cff397`
([#120](https://github.com/polds/factory/pull/120)). The evidence checkout was that
SHA on `main`, with one unrelated uncommitted path,
`internal/definition/testdata/invalid/duplicate-agent/agents/implementer/agent.md`.
The `day.har` window is 2026-10-19 11:52:52 AM to 11:58:51 AM PT (953 entries).
The script result is `M5 LIVE PASS` (2 passed, 1 skipped).
`spike/m5/.work/e2e/test-results/.last-run.json` records
`{"status":"passed","failedTests":[]}` (mtime 11:58:52 AM PT). Every run used
model `claude-sonnet-5-5` via VibeProxy at `host.docker.internal:8317`. Factory
`fac_01M5AR4J3839YRXTGZ9VMVERDH` (`m5`). This environment has no live
credentials, so `MODE=live` is not re-run here. `MODE=offline` passed earlier
on Peter's Mac; that run's id and time are not recorded. The `m5-offline` job
is in required CI.

The day work item `task_01M5AR5FJFZB9KREAPMN2YA7JC` (`m5-day`, GitHub
`polds/m5#42`) ended `human_handoff` / `complete`. Triage
`run_01M5AR5FJJ6GJQ84KNY81794A2`, planning `run_01M5AR5R1W77RD7MTDYQCS2HKJ`,
building `run_01M5AR5WWNN76110K8709FX451`, and reviewing
`run_01M5ARF682XWGJV2R3TG1WDZ9Q` all succeeded. On the building run, interrupt
`str_01M5AR5Y2DGSZR5H22XT748H7M` was POST 202 at 11:53:29.037 AM PT, and
follow-up `str_01M5AR5YRVQHTA93ACRZ8RTES4` was POST 202 at 11:53:29.755 AM PT
(text `m5-follow-up Reply with a one-line summary and no tool calls.`). Spec
approval `apr_01M5AR5V4ETANRBHDA54PQQ77G` was approved at 11:53:27 AM PT. The
pull request URL is <https://github.com/polds/m5/pull/7> (simulated
`pull_request` delivery). The Playwright trace artifact is `day-trace.zip`.

The infrastructure failure is building `run_01M5AR545EY7NVJR41EJZNBFES` on
`task_01M5AR4V2MFV4KAJ0A83N6QVJZ` (`m5-infra-kill`, `building` / `open`):
class `infrastructure`, code `container_killed`, exit 137, at 11:53:02 AM PT.
The one-line summary is not recorded. Triage `run_01M5AR4V2RKR02J8TV3KB1GKP4`
and planning `run_01M5AR505G30BRB7WDB8AFSEZH` on that work item succeeded.
Approval `apr_01M5AR541978C8KGEFZNFJMKTX` was approved at 11:53:02 AM PT. The
driver killed container `d50d32056123`.

The agent failure is triage `run_01M5AR55QCDR1CCKDF9P4XKD37` on
`task_01M5AR55Q9VTGSH73C3TC61WKV` (`m5-agent-failure`, `triage` / `open`):
class `agent`, code `agent_reported`, exit 10, at 11:53:04 AM PT. The one-line
summary is not recorded.

`task_01M5AR5F7DVWZFJT1ACFQ72Q3T` (`m5-question`) was `triage` /
`awaiting_input` at the last list. Its triage run is
`run_01M5AR5F7J06PFBKD9WTF4P5Q3`. The answer `staging-a` was POSTed to
`/work-items/{id}/input` at 11:58:44 AM PT, and resume was running at the last
capture. `task_01M5AR5EQQ8E98EADGV61GM7XC` (`m5-scratch`) was `planning` /
`awaiting_approval`. Triage `run_01M5AR5EQZTMSYFKB7TP7XAFE9` and planning
`run_01M5AR5P63M14TDKB92PCTF17Z` succeeded. Approval
`apr_01M5AR5VBB2QJWF08BJD8H9KCD` was seen and not decided; the evidence calls
it most likely that spec gate. `task_01M5ARFHSJ13WRG5K221BCZ0VK` (webhook
`whk_01M5AR4J3BQXCYC85XDZP9YR06`) was in triage, run
`run_01M5ARFHSVWKS9STEZQZZ50G3E`, running at the last capture.

Driver deliveries recorded HTTP 200 for issue `m5-issue-27770`, pull request
`m5-pr-31943`, and webhooks `m5-wh-30273` and `m5-wh-13330`. An idle line
names building run `run_01M5AR5WWNN76110K8709FX451` as running.

Peter's manual checklist (`KEEP_UP=1 MODE=live ./spike/m5/run.sh --manual`)
was signed off 2026-10-17 8:17 PM PT. Every item passed except the schema
404, which T51b then fixed.

Leak grep of every evidence file, including every member of `day-trace.zip`:
0 hits for the API key, 0 hits for every secret, key, token, or password
value, and 0 hits for the secret patterns (`sk-`, `gh*_`, Bearer tokens,
`xox`, `AKIA`, private key). The 321 `Authorization` headers in `day.har` are
the literal `REDACTED`. The non-secret model id `claude-sonnet-5-5` and the
VibeProxy base URL `host.docker.internal:8317` do appear.

Open item, separate from the Mac exit: `m5-live.yml` has not passed.
[Run 39296548765](https://github.com/polds/factory/actions/runs/39296548765)
and
[run 39303213478](https://github.com/polds/factory/actions/runs/39303213478)
failed in preflight. Each log shows `catalog probe failed` after curl returned
401. The `M1_OPENAI_*` repo secrets are set and masked in the logs. The
catalog probe sent no Authorization header. T51j
([#124](https://github.com/polds/factory/pull/124), `e38d200`) added
`M1_OPENAI_EXTRA_HEADERS`.
[Run 39319422444](https://github.com/polds/factory/actions/runs/39319422444),
[run 39330770655](https://github.com/polds/factory/actions/runs/39330770655),
and
[run 39345319401](https://github.com/polds/factory/actions/runs/39345319401)
failed as well.
[Run 39345319401](https://github.com/polds/factory/actions/runs/39345319401)
passed preflight and then failed on an upstream 429. No `m5-live.yml` run
has passed. Optional
`M1_OPENAI_EXTRA_HEADERS` supplies newline-separated `Name: value` request
headers for that endpoint (LiteLLM placeholder: `x-litellm-api-key: Bearer sk-...`).
An `Authorization` line replaces the default bearer header.

## M6 — Measure and improve (weeks)

- Scorers: eligibility (terminal `purpose` work only; class `agent` is
  eligible, and an empty class only when the run did not fail or cancel;
  infrastructure and configuration are not, and cancelled runs never are —
  [08](08-measure-and-self-improvement.md#eligibility-and-sampling)), deterministic
  sampling, judge runs, on-demand scoring.
- Benchmarks: suites, tasks, head-override replay, repo substitution, trial matrix,
  confidence intervals, the minimum-repetition refusal.
- Metrics: the dashboard set, with inline caveats.
- Self-improvement: failure ledger, batching, improvement runs, PRs with
  *Regressions addressed*, reviewer routing, and **every guard rail**
  ([08](08-measure-and-self-improvement.md#guard-rails)) — especially the rule that a
  definition change may not weaken `pipeline.approvals`.

**Exit criterion:** a scorer flags a recurring failure, the loop opens a PR editing a skill,
and a benchmark shows the fix improves the pass rate.

**CI live exit met.** GitHub-hosted runner (`m6-live.yml`, `workflow_dispatch`,
`MODE=live-ci`). `main` at `fd046e8`. Push CI for that commit is green:
[run 41242934272](https://github.com/polds/factory/actions/runs/41242934272).
[Live-ci run 41243409323](https://github.com/polds/factory/actions/runs/41243409323)
(2026-10-31, about 14:24–14:30 PT) printed `M6 LIVE-CI PASS`. Inputs: model
`nous/claude-sonnet-5.5` (judge the same), definition
<https://github.com/polds/factory-m6-definition>, reviewer `polds`, repetitions
10. Remote preflight (url, ls-remote, mint, token, reviewers, collaborator)
passed. Scorer `cite-sources` flagged 3 `missed` results:
`run_01M69XRQJMC31YQH6YJ7EWJKGG`, `run_01M69XRQ5RNXJQ58XK8JT2Q8C6`,
`run_01M69XRR179TQZ540Y8DQYQVF7`. Improvement batch
`ibt_01M69XS2P50T17DC41KTMXYM8Y`, improvement run
`run_01M69XS2VBXV8FSJTX76F84V4T` (`improve:implementer`). The loop opened
<https://github.com/polds/factory-m6-definition/pull/4>
(head `improve/ibt_01M69XS2P50T17DC41KTMXYM8Y`, base
`m6-run/ci-41243409323-1/main`, reviewer `polds` requested). It edits
`skills/cite-sources/SKILL.md`, replacing "Do not invent a required final
line…" with an instruction to end the final message with the exact line
`CONVENTION: cite-sources`. The `factory/config` check run completed on that
pull request (check run id 124662710759). No `pipeline.approvals` change.
Benchmark `bmr_01M69XSRZSHWW1D3E2W6PHMENT` (suite `convention`, task `cite`):
candidate `10/10` pass, 0 errored, Wilson 95% 0.7225–1.0000; baseline `0/10`
pass, 0 errored, Wilson 95% 0.0000–0.2775. D5 verdict: winner `Candidate`
("Candidate Wilson 95% lower bound 0.7225 is above baseline Baseline upper
bound 0.2775"). The remote ledger shows `m6-run/ci-41243409323-1/main`,
`.../candidate`, PR #4, and the `improve/` branch all `cleaned`. Trace
artifact `m6-evidence` (redacted before upload; an independent token scan was
clean). This is the CI (`live-ci`) exit. No laptop `MODE=live` run was done.
Earlier failed live attempts:
[41190302974](https://github.com/polds/factory/actions/runs/41190302974),
[41206299043](https://github.com/polds/factory/actions/runs/41206299043),
[41219012187](https://github.com/polds/factory/actions/runs/41219012187),
[41229523981](https://github.com/polds/factory/actions/runs/41229523981),
[41236919878](https://github.com/polds/factory/actions/runs/41236919878).

**Cancel cleanup.** [`m6-live.yml`](../.github/workflows/m6-live.yml) runs the
driver with `exec`, so an Actions cancel reaches it (line 7; the step is
`MODE=live-ci exec ./spike/m6/run.sh` at line 177). `if: cancelled()` runs
`--cleanup-remote` at line 179. The local SIGINT/SIGTERM cancel-window test
is `case_cancel_window` in [`t76b_cases.sh`](../spike/m6/t76b_cases.sh) (line
451), run by `spike/m6/run_test.sh` in CI. Normal-exit cleanup is run
41243409323's ledger (all `cleaned`). Actions cancel:
[run 41244172690](https://github.com/polds/factory/actions/runs/41244172690),
cancelled at 14:37:47 PT, after improver PR
<https://github.com/polds/factory-m6-definition/pull/5> opened. The driver's
SIGINT trap closed PR #5 3 s later. The `if: cancelled()` step "Clean up
remote state after cancel" succeeded. `remote-ledger.json` shows all 4
entries cleaned. There are no leftover refs or PRs.

## M7 — Kubernetes (weeks)

- Helm chart: control plane, workers, operator, migration hook, preflight hook.
- Kubernetes-backend worker hardening: preflight RBAC validation, Job watching, structured
  failure capture, `unschedulable_timeout`, graceful drain with a 600 s grace period.
- CRDs + operator + admission webhook; `factoryctl convert` both directions.

**Exit criterion:** `helm install` on a fresh cluster, `kubectl apply` a `Factory` and an
`AgentRun`, get a PR; `kubectl delete agentrun` actually stops the agent.

**CI live exit met.** GitHub-hosted runner (`m7-live.yml`, `workflow_dispatch`,
`MODE=live-ci`). `main` at `e7367d9`.
[Live run 41727044294](https://github.com/polds/factory/actions/runs/41727044294)
printed `M7 LIVE PASS wall 407s`. Cluster: kind v0.33.0 and node image
`kindest/node:v1.34.11` (both pinned in `scripts/ci/helm-lib.sh`). Chart
`factory` 0.1.0, values `spike/m7/values-live.yaml`, with
`operator.enabled=true` and `operator.installCRDs=true`. Factory `m7`.
AgentRun `m7-pr` is `run_01M6HQ8AKQBXGC9XGN7REFRV7M` (`succeeded`);
`status.prUrls` is
<https://github.com/polds/factory-m7-target/pull/2>. The implementer summary
in that run says reviewer `polds` was requested. AgentRun `m7-hold` is
`run_01M6HQ97TW2X9H3CGXFMWXEAFS`. Delete-to-cancel was 1s and the cancel
phase was 12s. The driver reaches `M7 LIVE PASS` only after that hold run's
task pod and Job are gone. Exit cleanup printed
`m7 cleanup: refs deleted=3 left=0 branches deleted=3 left=0 prs deleted=1 left=0`,
so pull request 2 was removed with the `m7-run` refs. Evidence artifact
`m7-evidence`. Cancel-proof of the workflow `if: cancelled()` step:
[Cancel-proof run 41756628979](https://github.com/polds/factory/actions/runs/41756628979).
The workflow was cancelled during the hold; the `if: cancelled()` cleanup
step ran and left 0 refs, 0 branches and 0 PRs.

## M8 — Hardening (ongoing)

Defined-factory invocation (`POST /factory/{uid}/invocations`) admits occurrences from
the console, API, allowlisted ingress with `occurrenceMode: fresh`, and schedule slots
keyed `schedule:{id}:slot:{due}`. Legacy `legacy_continue` schedules and coding-thread
intake still use the automation engine path.

Secret providers beyond the default; egress policy templates; per-run-VM backend via
one-shot Direct; gVisor/Kata RuntimeClass support; audit export; computer use with Xvfb and
screenshot artifacts; MCP endpoint; macOS Direct pool.

Multi-tenancy and the shared store for more than one `factoryd` replica moved to TF.
Those two are what a two-factory install needs. The rest of this list stays here.

---

## Sequencing rationale

- **Harness before control plane.** It is the only component without prior art. Building a
  beautiful orchestrator that then cannot run an agent is the obvious way to waste a
  quarter.
- **Protocol compatibility from day zero.** Keeping the upstream worker working in CI is a
  free, continuous test of the most intricate interface in the system — and it means four
  execution backends arrive essentially for free.
- **Gates before integrations.** Once untrusted intake is connected, an unenforced approval
  gate is a security problem rather than a missing feature.
- **Measurement before self-improvement.** A loop built on a scorer nobody validated
  proposes confident nonsense.
- **Kubernetes last.** It is the best-understood part and the least uncertain. Doing it
  early feels productive and teaches you nothing.

## Testing strategy

| Layer | Approach |
| --- | --- |
| Protocol | Golden-file tests of every message, both directions, plus a conformance run against the **unmodified upstream worker** in CI |
| Harness | `harness verify` fixture suite per adapter; a planted-secret redaction test |
| Scheduler | Deterministic simulation: inject reject/timeout/disconnect/eviction sequences, assert no run is lost or double-run |
| Definition | Property tests on inheritance (sparse override, replace-not-merge, `required_repos` extension); corpus of valid and invalid trees |
| Orchestrator | Table-driven stage-machine tests, including revision loops hitting `revisionLimit` and gates blocking |
| Ingress | Replayed real provider payloads; signature verification; duplicate-delivery idempotency |
| Security | Negative tests: secret never in a `tool.call` event or an API response; weakening `approvals` is rejected; expired forge token cannot push |
| End-to-end | A fixture repository with seeded issues; a nightly run of the full pipeline on a local model so e2e does not depend on a paid API |

The deterministic scheduler simulation is the highest-value test in the list. Every
failure mode in this architecture that actually loses work — lease expiry, reject storms,
worker disconnects mid-run, duplicate terminal messages — is a concurrency bug that will
not reproduce under manual testing.

## M9-N — Native activation and budgets

Native mode freezes `reportsTo` and `spawnableBy` on the invocation. Delegate, park, wake, join, and cancel run in one transaction with the refusal. Only the stage owner reaches `advanceAfterTerminal`. Ancestor budgets reserve, settle, and alert in integer cents. The Claude Code tools `native_delegate` and `native_wait` call those production routes. `spike/m9/run.sh` is offline only and drives the adapter through the real server with Linear absent.

## M10-A — Offline scanner acceptance

Offline only. Not the next milestone. A green offline run is synthetic native acceptance. It is not scanner acceptance, and the actual backend is not determinable. `paidProbeAllowed` stays false. INV-GATEWAY, INV-SECURITY-GATE, and INV-ATTESTATION stay GAP. M10-G is frozen, so those rows are not waiting on a scheduled gate.

```bash
MODE=offline ./spike/m10/run.sh
```

The driver prints `m10 offline PASS`. The same definition covers two schedule slots and one pinned pull-request input. Zero findings are valid. Linear configuration is refused. The optional bridge `factory-outbound-bridge` stays disabled and `sendCount` stays 0. Details and the blocked live rows are in `docs/15-native-scanner-acceptance.md`.

`.github/workflows/m10-live.yml` is manual and fail-closed. Job `gate` waits on environment `m10-live` and a `confirm` input of `m10-live`. It has not been dispatched. There is no live run id. It does not deploy a schedule against a live host.

| Row | State | Run ID |
| --- | --- | --- |
| Backend attestation | absent | none |
| `paidProbeAllowed` | false | none |
| `m10-live` dispatch | not dispatched | none |

## M10-G — Frozen

Formally frozen. Not next. Not scheduled. No live Docker or cluster attestation is part of this sequence. `paidProbeAllowed` stays false. Do not dispatch `m10-live.yml`. The offline record is M10-A.

## TA — Target-agnostic core

Design: [16](16-target-agnostic-core.md). One self-hosted `factoryd` serves many factories. Each factory is a registered definition with its own repos, role-source paths, hierarchy limits, publish target, evidence paths, secret grants, and snapshotted spend rates. Dreaming is one example factory. The conformance suite also runs a second synthetic factory so isolation is part of the proof.

Five PRs, in order: schema, role source and hierarchy, publish/evidence/price plus factory-scoped secrets and API keys, the denylist CI guard, then the conformance suite. Offline tests stay green on every PR. The last PR deletes `deploy/dreaming-live` and `spike/dreaming`, points the manual live workflow at two definition files, and replaces Helm `workers[].proof` with `securityProfile: locked`. That workflow stays `workflow_dispatch` only. TA does not dispatch it. The inference gateway URL stays a deployment singleton.

Out of scope for TA: live gateway rate fetch ([#217](https://github.com/polds/factory/issues/217) fills the per-factory price document), per-factory inference gateways, a GitHub App key per factory, dotted-line grants, ancestor shortcut, merge or ready publish, the console, and TF (chart images, the multi-replica store, and the authorized live run).

## TF — Two-factory deployment

Design detail: [16](16-target-agnostic-core.md). TF starts after TA-5. Its exit is one published chart, real images, a fresh-cluster `helm install`, two factories on two different repos in that deployment, each opening one draft pull request, and live proof that neither factory can read or spend the other.

The first authorized live run is TF-1, not a TA PR. TA-5 only changes the workflow so its inputs are definition files. TF-1 is the first dispatch.

### TF-1 — First authorized live run

The former D6 live run. One `factoryd`. Two definition files, passed in by the workflow. No hardcoded Dreaming repo, ref, pin, or persona path. Each definition sets `budget.ceilingCents: 2500`. Each run request sets `ceilingCents: 2500`. A request above the definition fails before queue. The harness and the workflow must not embed that cap. Both publishes stay drafts. The publisher still has no merge, ready, label, or review call.

Paths: `.github/workflows/conformance-live.yml`, and two definition files passed as inputs. `examples/widget-factory/` is the offline fixture. It is not the live second factory. Peter supplies the live second definition at dispatch: a real repo with the GitHub App installed, role files at a pinned commit, and an issue key. The workflow reads that repo from the file.

Acceptance: one dispatch runs both definitions; each opens one draft pull request; a factory-scoped key for one factory gets an empty 404 on the other's run; the deployment admin key is not that check; a charge on one factory leaves the other's `factory_budgets` spent and reserved cents unchanged; counted spend on each factory stays at or under 2500 cents; both pull requests are still drafts at the end. `scripts/check-target-agnostic.sh`, scanning `.github/workflows/` and `deploy/helm/` as well as `internal/` and `cmd/`, exits 0.

Verify: the orchestrator dispatches `workflow_dispatch` after preflight is green on the merged SHA. An agent does not dispatch it.

### TF-2 — Shared definition store

The multi-replica leftover from M8, plus the per-factory git source. API-backed definitions are per pod today (`docs/10-kubernetes-and-helm.md:392-395`). Through TA the process has one git URL. TF needs both replicas of one install to serve both factories, each with its own source.

Paths: the definition apply and read path in `internal/server/` and `internal/store/`, the operator replica guard in the Helm chart, `docs/10-kubernetes-and-helm.md`.

Acceptance: two `factoryd` replicas, one database. Apply on one replica is visible on the other. Killing either replica leaves both factories serving. Chart-only mode may keep its default of 2 replicas. Operator mode may set `controlPlane.replicas` above 1. Each git-backed factory has its own poller. A new commit on factory A's remote reloads A and leaves factory B's applied digest unchanged.

Verify: an integration test applies a definition on replica A and reads it from replica B, then the reverse. A second case advances only A's git remote and checks B's digest.

### TF-3 — Publish chart images

The chart still defaults to `ghcr.io/acme` (`deploy/helm/factory/values.yaml:5`). This task publishes real images and removes that placeholder from the chart the operator installs.

Paths: `deploy/helm/factory/values.yaml`, the image build workflow, `deploy/helm/factory/tests/golden/**`.

Acceptance: `helm template` of the published chart contains no `ghcr.io/acme`. Tags are pinned. An empty tag or `latest` still fails the render. Schema examples in other docs may keep an `acme` image name. Those are not the chart.

Verify: render the chart and search the output for `ghcr.io/acme`.

### TF-4 — Fresh-cluster install

Paths: a `spike/tf/` driver or the chart's install notes, two definition files, two target repos.

Acceptance: a new cluster, `helm install` of the published chart, two factories registered, each listing a different repo, each opening one draft pull request on its own repo. Neither pull request is merged.

Verify: the driver prints the two draft URLs and exits non-zero if either response is not a draft.

### TF-5 — Live isolation on the install

The multi-tenancy leftover from M8, proved on the TF-4 cluster rather than on the Actions workflow.

Acceptance: from that deployment, a factory-scoped key for A cannot read B's runs, role bytes, or secret values, and cannot charge B's ceiling. `FACTORY_API_KEY` is the operator admin and is not this actor. Both caps are the definition value 2500 cents. The run request cannot raise them. Draft only, same as TF-1.

Verify: the install driver runs the cross-read and cross-spend checks after both draft pull requests exist, and prints `tf live PASS`.

TF-1 can proceed beside TF-2 and TF-3. TF-4 waits on TF-2 and TF-3. TF-5 is the last check of TF-4. TF does not unfreeze M10-G.

## TG — Onboarding and multi-org

Peter's DC-7 answer (2026-12-08 10:27 PST) places this milestone after TF: onboarding and multi-org, proved on a third repository. This section is the design. Peter reviews the scope before any implementation pull request. This change does not implement TG.

Factory core stays target-agnostic ([16](16-target-agnostic-core.md)). One `factoryd` serves many factories. A factory is one applied definition ([16](16-target-agnostic-core.md#tenancy)). This section names no target repository. Peter supplies the third repository and its definition, as he supplies the live second definition for [TF-1](#tf-1--first-authorized-live-run). Where that file lives and how it is registered are open question 10. The proposal joins the TF install by an admin API put, or a CRD in operator mode, with the file outside this repo. `examples/widget-factory/` stays the offline fixture from TF-1. It is not the proof.

The live proof starts after TF. The quickstart text, TG-2, and TG-4's policy text can be written earlier. Its exit is that third repository onboarded from a definition and agent files. On the TG-1 pull request, `git diff --name-only <base>...<head> -- cmd internal web deploy` is empty. That filter does not show `spike/tf/`. The unfiltered range may add the quickstart text and, for the factory-git join, which is not the proposal, the `third_definition` input in the TF-4 driver under `spike/tf/`. `third_definition` is a driver input, not a path. The proposal's join is the admin API put or the Factory CRD, and that range adds no definition file. Definition files appear in that unfiltered range only under question 10's factory-tree-at-main answer, which is not the proposal. `factory_sha` is merged main only under question 10's factory-tree-at-main answer. Under the unmerged-commit answer it is that commit and is not main. A join dispatch opens one draft with counted spend at or under 2500 cents. A separate-install dispatch opens two drafts, and the spend authorization covers up to 5000 cents. The exit also includes the console on the selected factory, per-factory App identity and gateway under questions 5 and 6, a written chart release policy, and the multi-org proof question 1 selects. For several organizations on one factory, that proof is one factory and one repository per run. A run that lists both organizations stays fail-closed. TG-1 through TG-4 are that exit. TG follows TF's exit: one published chart, real images, a fresh-cluster install, two factories on two repositories, and live isolation ([TF](#tf--two-factory-deployment)). D6 stays the historical note under TF-1. TG does not reopen it and does not unfreeze M10-G.

Multi-org is open question 1, and the reading Peter selects is an acceptance of this milestone. Several organizations on one factory's `repositories` list: the third repository is in a different GitHub organization from the TF repositories and is listed on one factory, and the minted token names only repositories that factory lists ([16](16-target-agnostic-core.md#decisions)). A run whose repositories span two organizations takes the installation of `repos[0]` (`internal/server/m4_wire.go:351-359`). That mint fails closed. TG-3 does not add per-installation minting. This reading's proof is one factory whose repositories span two organizations, with each run on a single repository. Several factories: the third repository is its own factory, TG-2 shows it without the other factory's run ids, and TG-3 keeps the identities apart under questions 5 and 6. Both: both of those rows.

Implementation waits on the open questions below. The acceptance on each item is the proposal those answers can change. Until TG-3 adds a per-factory field, every factory uses the [16](16-target-agnostic-core.md#tenancy) singleton, as today. After TG-3, an omitted App identity, gateway, or per-factory credential either fails closed (the proposal) or uses that singleton (if open question 6 allows it). It never uses another factory's value, an unprefixed secret, or a planted token. An empty `global.image.tag` or the value `latest` is a deployment value, not a factory value, and fails the render ([10](10-kubernetes-and-helm.md#m7-applied), `deploy/helm/factory/templates/_helpers.tpl:8-10`).

### TG-1 — Bring-your-own-repo quickstart

Peter registers a repository this deployment does not already serve by supplying a definition and agent files. Where those files live is open question 10. The proposal registers them with the admin API put, or a CRD in operator mode, and does not commit them. TF-1 already takes a definition file at dispatch. A `path` source is dev and the chart bootstrap factory only (`docs/16-target-agnostic-core.md:62`). Further factories are a git URL, an API put, or a Factory CRD (`docs/16-target-agnostic-core.md:72`). TG-1's pull request does not change `factoryd`, the chart, or the console. TG-2 and TG-3 change those in their own pull requests.

The definition is the tree in [03](03-definition-schema.md#factoryyaml). Agent instructions are `agents/<name>/agent.md` ([03](03-definition-schema.md)). Role-source seat files are a separate pin from those agent files ([16](16-target-agnostic-core.md#role-source)). Which of the two the quickstart includes is open question 3. The load path stays the one validator. The quickstart adds no importer.

`.github/workflows/conformance-live.yml` has two definition inputs, `definition` and `second_definition`, both required (lines 36-43). The dispatch also requires `mode`, `confirm`, `factory_sha`, and `role_blobs` (lines 21-47). `definition` is a path in the checkout at `factory_sha` (lines 94-96), read by `conform read-defs` (lines 120-128). The workflow starts its own `factoryd`. It cannot register a third factory on the TF install. `spike/tf/` is not in the tree. [TF-4](#tf-4--fresh-cluster-install) describes a driver that takes two definition files.

`conformance-live.yml` reads definition paths from the `factory_sha` checkout only. TG-1 does not edit it. A separate-install dispatch that uses it opens two drafts and can spend 5000 cents. Where the file lives and how it is registered are separate. Chart-only mode starts with one bootstrap factory (`docs/16-target-agnostic-core.md:72`). A join onto the TF install registers the next factory with the admin put that already exists (`PUT /api/v1/factory/{name}/definition`, `internal/api/handler.go:72`, `internal/api/definition_push.go:56`, `internal/server/definition_api.go:43`; `factoryctl definition push`, [04](04-protocols-and-apis.md#factories-and-definitions)) or with the Factory CRD (`deploy/helm/factory/crds/factory.dev_factories.yaml`). That is the proposal: the file stays outside this repo. The `third_definition` input on `spike/tf/` is only the factory-git join, which is not the proposal. A supported join opens one draft at or under 2500 cents.

| Question 2 | Question 10 | TG-1 live vehicle |
| --- | --- | --- |
| separate | factory tree at main | `conformance-live.yml`, `factory_sha` is merged main. Not the proposal. |
| separate | unmerged `factory_sha` | `conformance-live.yml` at that commit. Not the proposal. |
| join | factory tree at main, or unmerged `factory_sha` | `spike/tf/` `third_definition`. Not the proposal. |
| join | file outside this repo | Admin API put, or a Factory CRD in operator mode. The proposal. |
| either | `definition.repo` | Unsupported. No field in `internal/definition/`. No TG item. |

Paths, when implemented: the quickstart text. The proposal adds no driver. The `third_definition` input is only the factory-git join, which is not the proposal. The definition and agent files are in this pull request only under question 10's factory-tree-at-main answer. No path under `cmd/`, `internal/`, `web/`, or `deploy/`. No path under `.github/workflows/`.

Acceptance: a third repository, distinct from the two TF repositories, is registered from those files. On the TG-1 pull request, `git diff --name-only <base>...<head> -- cmd internal web deploy` is empty. The unfiltered range may add the quickstart text and, for the join answer, the `third_definition` input under `spike/tf/`. Definition files are in that unfiltered range only under question 10's factory-tree-at-main answer. `factory_sha` is merged main only under question 10's factory-tree-at-main answer. Under the unmerged-commit answer it is that commit and is not main. Each definition sets `budget.ceilingCents: 2500`. Each run request sets `ceilingCents: 2500`. A request above the definition fails before queue. On a join dispatch, counted spend on the third factory stays at or under 2500 cents and the publisher opens one draft. On a separate-install dispatch, each definition opens one draft and counted spend on each stays at or under 2500 cents, so the dispatch can reach 5000 cents. Publish stays draft-only: no merge, ready, label, or review call ([16](16-target-agnostic-core.md#security-properties-that-stay)). `scripts/check-target-agnostic.sh` exits 0. The multi-org row question 1 selects holds for this repository.

Verify uses the vehicle in that table. An unsupported pair has no TG-1 live dispatch. The proof log records each draft URL and the counted spend. `git diff --name-only <base>...<head> -- cmd internal web deploy` on the TG-1 pull request is empty. The unfiltered range contains the `third_definition` input under `spike/tf/` only for a supported join. An agent does not dispatch. When question 9 keeps a live proof, the orchestrator dispatches the vehicle question 2 names, after the spend authorization that question names. When question 9 selects offline, that dispatch does not run, and the implementation PR names the offline command. Open question 9 is the supplier, that live-or-offline choice, and who authorizes the spend. The proposal is Peter, a live dispatch, and Peter's authorization, as TF-1. Under the separate-install answer that authorization covers both drafts and up to 5000 cents. Under the join answer it covers the third factory's 2500 cents. The 2500 cent ceiling on each definition stays under either answer.

### TG-2 — Console factory switcher and per-factory views

[09](09-web-console.md#surfaces) draws a factory rail beside the sections. The rail is the button list in `web/console/src/shell/AppShell.tsx:48-69`. The section table at `web/console/src/shell/AppShell.tsx:7-21` already scopes work items, inbox, definition, scorers, benchmarks, improvement, automations, webhooks, deliveries, and secrets to `/f/$factory/...`. Dashboard (`/`), Runs (`/runs`), and Workers (`/workers`) are `needsFactory: false`. Choosing a factory navigates only when the path already has a section (`web/console/src/shell/AuthedShell.tsx:28-37`). From Dashboard, Runs, or Workers the click records the pick and stays on that page. Dashboard's subtitle is "All factories" (`web/console/src/features/dashboard/index.tsx:90`). Runs uses the same subtitle (`web/console/src/features/runs/list-page.tsx:77`) and filters by agent, status, source, model, worker, and failure class, with no factory filter (`web/console/src/features/runs/types.ts:16-23`). Workers reads "All factories · workers connect to factoryd and pull runs by pool" (`web/console/src/features/workers/index.tsx:93`).

The rail lists `GET /api/v1/factory`. A factory-scoped key receives only its factory. A GET whose path uid is another factory is an empty 404 (`internal/api/scope.go:86-88`, `internal/api/scope_test.go:227-228`). `docs/04-protocols-and-apis.md:186-188` still says a path-uid mismatch is 403. That sentence is stale for GET. This section follows the code. TG-2 does not edit docs/04. A query that names another factory, including `factory_id`, is 403 (`internal/api/scope.go:237-239`, `internal/api/scope_test.go:298-299`). A non-GET whose path uid is another factory is 403 (`internal/api/scope.go:91`). The isolation test's path-uid non-GET is `POST /api/v1/factory/fac_a/definition:apply`, which returns 403 earlier (`internal/api/scope.go:72-74`, `internal/api/scope_test.go:278`) and does not reach line 91. A POST whose body names another factory is 403 at `internal/api/scope.go:211`, called from `internal/api/handler.go:339` (`internal/api/scope_test.go:264-265`). The deployment admin key still lists every factory. The console stays on the public API ([09](09-web-console.md)). `GET /api/v1/agent/runs` already accepts `factory_id` ([16](16-target-agnostic-core.md#tenancy)). TG-2 does not add a console-only route.

Acceptance, under question 4. The proposal: with two factories visible to the caller, the selected factory is the Dashboard and the Runs list. Those views do not show the other factory's run ids, secret names, or definition bytes. If question 4 keeps Dashboard and Runs on all factories, the admin key still sees every factory on those pages, and a scoped key's Dashboard and Runs still show only that key's factory. A scoped key's rail has one factory, and switching does not widen the key. Workers stay the shared pool (one worker API key, [16](16-target-agnostic-core.md#tenancy)) under the proposal. Workers on the selected factory are unsupported in TG-2. Worker rows carry no factory (`internal/api/console_types.go:319-345`), and that API change is outside `web/console/` and [09](09-web-console.md). Workers stay the shared pool.

Paths, when implemented: `web/console/` and [09](09-web-console.md).

Verify: a console test with two factories, and the same screens under a factory-scoped key. The admin key is not the actor in the isolation check.

### TG-3 — Per-factory GitHub App identity and inference gateway

Both are deployment singletons today ([16](16-target-agnostic-core.md#tenancy)):

- GitHub App id and private key. A minted token names only repositories that factory lists. `app` mode is required once a second factory is registered. Applying a second factory in `pat` mode fails closed.
- Inference gateway URL from `FACTORY_INFERENCE_OPENAI_COMPATIBLE_BASE_URL`, and one companion key. Every factory on the process uses that URL. The schema accepts `inference.providers[].baseUrl` ([03](03-definition-schema.md#factoryyaml)). Assignment does not read it. Per-factory gateways are the later option named in that tenancy section. TA left both items for later ([16](16-target-agnostic-core.md#out-of-scope)).

TG-3 is that later work. Factory A's model call uses A's gateway and A's inference credential. A's minted token still names only A's repositories. A does not read B's App private key, B's gateway URL, or B's inference credential. The per-factory gateway URL is `inference.providers[].baseUrl` ([03](03-definition-schema.md#factoryyaml)). Assignment today copies `Config.InferenceBaseURL` (`internal/server/assign.go:94-95`). The inference credential moves to `FACTORY_SECRET_<factoryID>__<NAME>`. Today it is the singleton `InferenceAPIKey` (`cmd/factoryd/config.go:122`, `internal/server/assign.go:97-98`). Under question 5's distinct-key answer the App private key is an operator-only slot, not an entry in `FactorySecrets`. `resolveFactorySecret` reads only that map (`internal/server/native_assignment.go:46-64`), so it cannot return the key. A grant that names the key fails apply or resolves nothing. The App key is not an agent secret (`docs/16-target-agnostic-core.md:301`), and no token reaches a seat (`docs/16-target-agnostic-core.md:83-84`). A missing per-factory credential fails the mint or the call. It does not fall through to B. Whether omission may instead keep the deployment singleton is open question 6, and that question covers a missing credential as well as a missing identity or gateway URL. Whether identity is a distinct App id and private key per factory, or an installation id of the one deployment App, is open question 5. Under the installation-id answer, where the factory-declared id lives is also question 5. A `factory.yaml` field means TG-3 adds that schema key. A factory-scoped setting beside the TA-3 secret map, not a secret value, means TG-3 adds no `factory.yaml` key. This design does not pick the home.

A run prices from `inference.rates` frozen on the invocation (`internal/server/server.go:50-51`). #225, which completed [#217](https://github.com/polds/factory/issues/217), fills the legacy process `SpendPrice` from `GET {InferenceBaseURL}/model/info` when a cap is set and no explicit price is configured (`internal/server/spend_gateway.go:12-21`, `internal/modelinfo/derive.go:28`). It does not write `inference.rates`. Open question 7 is whether TG-3 copies gateway rates onto that per-factory document. A yes is that copy. It is not a reopen of #217. The ceiling hard stop already stands without it ([16](16-target-agnostic-core.md#out-of-scope) still names #217 for the fill; that sentence is stale relative to #225).

Paths, when implemented: factory-scoped App and gateway configuration, the mint path, and the assignment path that copies the gateway URL. The same change updates the text that still says these are deployment singletons: [16](16-target-agnostic-core.md) Decisions (`docs/16-target-agnostic-core.md:520`, `docs/16-target-agnostic-core.md:524`), the tenancy note that a different gateway is a separate deployment (`docs/16-target-agnostic-core.md:38`), and the Helm rows for the App id and private key and for `InferenceBaseURL` (`docs/16-target-agnostic-core.md:301`, `docs/16-target-agnostic-core.md:304`). The chart gains a `FACTORY_SECRET_<factoryID>__<NAME>` slot for the inference credential. The distinct-key answer adds an operator-only slot for the App private key, outside that map. The installation-id answer does not add a second private key. `values.yaml` still does not gain a target repository ([16](16-target-agnostic-core.md#helm-and-config)).

Acceptance, under each answer. Question 5, a distinct App id and private key: two operator-only keys. A does not read B's key. A's token repository list is A's list. A's assignment base URL is A's URL. A grant that names A's key fails apply or resolves nothing. The test calls `resolveFactorySecret`. Question 5, an installation id of the deployment App: one App id and one private key. Today's mint already resolves the installation per repository with `InstallationByRepo` (`internal/forge/github/token.go:65-74`), called from `internal/server/m4_wire.go:351`, `internal/server/m6_tokens.go:83`, `internal/server/publish_draft.go:331`, and `internal/server/m8_pin.go:71`. `internal/store/installations.go:13` maps an installation id onto a factory for ingress. It is not a declared expected id, and the mint does not read it as one. The declared id lives where question 5 puts it. A `factory.yaml` field: TG-3 adds that key, and the mint fails closed when `InstallationByRepo` does not return it. A factory-scoped setting beside the TA-3 secret map: TG-3 adds no schema key, and the same mismatch fails closed. There is no second private key. A's assignment base URL is still A's URL. A run that lists repositories in two organizations still mints from `repos[0]` and fails closed. TG-3 does not add per-installation minting. Question 1's several-organizations proof is one repository per run. Question 6, omission fails closed: a factory whose App identity is removed fails the mint, a factory whose gateway is removed fails the model call, and a missing per-factory credential fails the mint or the call. No request reaches B's gateway, B's installation, B's secret, or the deployment singleton. A factory that exists before TG-3, including the chart bootstrap factory, has none of those per-factory values. The operator copies each value onto the per-factory slot before that deploy, as the TA-3 secret copy does (`docs/16-target-agnostic-core.md:26`). Without that copy, mint and the model call fail. A fresh install's bootstrap factory uses `bootstrap.<NAME>` until its id exists (`docs/16-target-agnostic-core.md:26`). Question 6, omission keeps the deployment singleton: the omitted field, including a missing per-factory credential, uses that singleton, and it still does not use B's value. Under every answer, B's spent cents and B's secret values are unchanged. `scripts/check-target-agnostic.sh` exits 0.

Verify: an integration test with two factories. The deployment admin key is not the isolation actor.

### TG-4 — Chart release and versioning policy

TF-3 publishes real images and removes `ghcr.io/acme` from the chart the operator installs ([TF-3](#tf-3--publish-chart-images)). The chart is `version: 0.1.0` and `appVersion: "0.1.0"` (`deploy/helm/factory/Chart.yaml:5-6`). `global.image.tag` is pinned. An empty tag fails the render rather than defaulting to `latest` ([10](10-kubernetes-and-helm.md#chart-decisions)). The value `latest` fails the render ([10](10-kubernetes-and-helm.md#m7-applied), `deploy/helm/factory/templates/_helpers.tpl:8-10`). Helm does not upgrade CRDs. `factoryctl crds apply` is the CRD upgrade path ([10](10-kubernetes-and-helm.md#m7-applied)).

No release policy is written. This design does not choose a new version, a compatibility rule, or a chart-package registry. Open question 8 is that choice. The policy keeps the pin rule and the CRD rule, and it names no target repository.

Acceptance: the policy states how `version` and `appVersion` move relative to the image tags TF-3 publishes, who cuts a release, where the chart artifact is published, and the compatibility rule question 8 selects. That rule covers chart versus `factoryd` image skew, and whether a CRD change bumps the chart major or the minor. This design does not choose it. A release under that policy uses pinned tags. CRD upgrades stay `factoryctl crds apply`.

Verify: the policy text is the proof. The TF-3 render check still finds no `ghcr.io/acme`. This design does not cut a release.

Question 1 chooses the multi-org acceptance. TG is not done on a reading question 1 did not select. TG-1's claim that the repository is a third one waits on TF-4 and TF-5. The quickstart text can be written earlier, and it names no repository. The proposal joins the TF install by the admin API put, or by a CRD in operator mode, and does not wait on the TF-4 driver. The factory-git homes use `conformance-live.yml` or `spike/tf/` and are not the proposal. TG-2 uses the console and the factory list as they are. It does not wait on TG-3. TG-3 waits on TF-5 before a second credential is live. TG-4's policy text can be written beside TF-3. A release the policy governs waits until TF-3 has removed `ghcr.io/acme` from the installed chart. When question 9 keeps a live proof and question 2 joins the TF install, the install supplies the per-factory key, and that live proof waits on TG-3 for a distinct key. The installation-id answer waits on TG-3 for the declared-id check, and it does not wait on a second private key. When question 2 is a separate install, question 5 is a distinct App key, and question 9 keeps a live proof, `conformance-live.yml` still carries one App id and one private key (`M6_GITHUB_APP_ID` and `M6_GITHUB_APP_PRIVATE_KEY`, lines 133-158). TG-1 does not edit that workflow. Peter picks one of two results, tied to questions 2 and 5. The live proof uses that shared key, and the distinct-key proof is TG-3's integration test. Or Peter merges a workflow change himself, outside TG-1, that passes the per-factory key, and the TG-1 live proof waits on that merge. The installation-id answer uses the one key already in the workflow. Offline does not dispatch. Question 9 selects the supplier, live or offline, and who authorizes the spend, including the 5000 cent separate-install total. The 2500 cent ceiling on each definition does not wait on that question. Question 10 separates where the file lives from how it is registered. The proposal is the admin API put, or a CRD in operator mode, with the file outside this repo.

Out of scope: implementing any TG item in this change; redoing TF-4; a target repository name in core, the chart, a workflow, or this section; merge, ready, labels, review requests, or comments on the published pull request; per-factory Slack or Linear apps, a second webhook URL, and a per-factory evidence admin URL ([16](16-target-agnostic-core.md#tenancy)); `dotted_to` and `allowAncestorShortcut`; untrusted operators on one database (one Helm release is one operator); copying gateway rates onto `inference.rates` unless question 7 adds it; unfreezing M10-G; an agent dispatching a live workflow; filing new issues from this design.

Open questions for Peter:

1. Does multi-org mean several organizations on one factory's `repositories` list, several factories, or both? Several organizations on one factory: one factory, one repository per run. A run that lists two organizations stays fail-closed. TG-3 does not add per-installation minting.
2. Does the third repository join the TF deployment, or a separate install? When this answer is a separate install and question 5 is a distinct App key, and question 9 keeps a live proof, Peter also picks: the live proof uses the one App key already in `conformance-live.yml` and the distinct-key proof is TG-3's integration test, or Peter merges a workflow change himself outside TG-1 and the live proof waits on that merge.
3. Which files does the quickstart require, and which page holds the text?
4. Do Dashboard and Runs follow the selected factory, as proposed above? If they stay on all factories, the admin key still sees every factory there, and a scoped key's Dashboard and Runs still show only that key's factory. Workers on the selected factory are unsupported in TG-2: worker rows have no factory (`internal/api/console_types.go:319-345`), and that change is outside `web/console/` and docs/09. Workers stay the shared pool.
5. Is a per-factory GitHub App identity a distinct App id and private key, or an installation id of the deployment App? Under the installation-id answer, where does the declared id live: a `factory.yaml` field, which adds a schema key, or a factory-scoped setting beside the TA-3 secret map, which adds no schema key? `internal/store/installations.go:13` is the ingress map, not that declared id. The separate-install plus distinct-key choice is on question 2.
6. May a factory omit the App identity, the gateway, or the per-factory credential and keep the deployment singleton, or does omission fail closed? Fail closed includes the operator copy, before the TG-3 deploy, of each value onto the per-factory slot for every factory that already exists, including the bootstrap factory (`docs/16-target-agnostic-core.md:26`).
7. Does TG-3 copy gateway rates onto the factory's `inference.rates`? #225 already fills the legacy process `SpendPrice` from the gateway catalog and does not write that field. A yes is the per-factory copy, not a reopen of #217.
8. Do `version` and `appVersion` stay equal? Is a chart release a GitHub Release, an OCI artifact, or both? Who cuts it, and which doc holds the policy? What is the compatibility rule: chart versus `factoryd` image skew, and does a CRD change bump the chart major or the minor?
9. Who supplies the third repository and its definition, is the TG-1 proof live or offline, and who authorizes the spend? The proposal is Peter supplies the definition, kept outside this repo and registered by the admin API put or a CRD (question 10), the proof is live, and Peter authorizes the spend before the orchestrator dispatches, as TF-1. A different supplier is the person the answer names. Offline means no live dispatch, and the implementation PR names the offline command. Under the separate-install answer the authorization covers both drafts and up to 5000 cents. Under the join answer it covers the third factory's 2500 cents. The 2500 cent ceiling on each definition stays under either answer.
10. Where does the third repository's definition file live, and how is it registered? Factory tree at main, and an unmerged factory commit, are checkout paths for `conformance-live.yml` or `spike/tf/`. They are not the proposal. TF-1 already takes the definition as a file at dispatch and does not commit it. The proposal follows that: join the TF install, file outside this repo, registered by the admin API put or by a Factory CRD in operator mode. `definition.repo` is unsupported. There is no such field in `internal/definition/`, and no TG item adds one.

## D6 — Live-run preflight and draft publication (historical)

Historical. Superseded by TF-1: two definition files, no hard-coded target. D6a stops a role-files run at a server-computed worst-case cost. D6b opens one draft pull request after the reviewer's exact commit passes. D6c is the preflight, the driver, and the manual workflow. The workflow is `workflow_dispatch` only. It is not dispatched from an agent. TA-5 re-points this preflight and that workflow at two definition files. The command below is the conformance script. The first authorized live run is TF-1, not the end of TA: two definitions on one `factoryd`, live isolation, a 2500 cent cap from each definition and each run request, draft pull requests only.

The offline proof is:

```bash
MODE=offline ./e2e/conformance/run_test.sh
```

That command prints `conformance offline PASS`. It fails each of P1–P14 on its own case, passes the secure case, and runs the widget isolation checks. With `FACTORY_TEST_DATABASE_URL` and `FACTORY_TEST_S3_ENDPOINT` set, it also rehearses the chain against a fake model and a fake GitHub: one draft pull request, a tiny ceiling, HTTP 402, cancel, a missing sentinel, a compile-only red transcript, and a second dispatch stopped before another model call. `mode=live` checks each definition's `roleSource.repo` out at its pin. That repo is not the publish repo. The chain runs only after every preflight row passes. The live dispatch and `mode=preflight` against github.com are not run here.

## Open questions to resolve with measurement

- Scheduler policy (U3) is inferred. Instrument time-to-assignment and reject
  rate from M2 and revisit once there is real load.
- The stage-skip predicates (`whenScopeClear`, `whenIntakeHasScope`) need definition. Start
  conservative — never skip — and loosen with evidence from scorer results.
- Is `generic-openai` good enough to be the reference harness, or does a credible factory
  require a frontier-model adapter? Decide with a benchmark, not an opinion.
