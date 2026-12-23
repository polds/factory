# 10 — Kubernetes CRDs and Helm

Two Kubernetes modes. They are not alternatives to each other so much as two answers to
"where does the definition live".

| Mode | Source of truth | Chart installs | Use when |
| --- | --- | --- | --- |
| **Chart-only** | Git (or local) definition tree | `factoryd`, workers | You want GitOps on a Git repo and a plain namespace-scoped install |
| **CRD mode** | Kubernetes API | + `factory-operator`, CRDs | You already drive everything through the cluster API, ArgoCD/Flux, or need cluster-native RBAC and admission on factory resources |

Upstream's chart deliberately creates **no CRDs and no cluster-scoped RBAC**
(O: observed). We keep that as the default, because it is the right default — a
namespace-scoped install needs no cluster-admin. CRD mode is additive and entirely our own
design, not a reconstruction.

## CRDs

API group `factory.dev`, version `v1alpha1`. The custom resources mirror the definition
documents one-for-one ([03](03-definition-schema.md)) so a tree and a set of manifests are
mechanically convertible — `factoryctl convert ./definition-tree` emits manifests, and
`factoryctl convert --from-cluster` goes the other way.

| Kind | Scope | Maps to |
| --- | --- | --- |
| `Factory` | Namespaced | `factory.yaml` |
| `FactoryAgent` | Namespaced | `agents/<n>/agent.md` |
| `Automation` | Namespaced | `automations/<n>/automation.md` |
| `Runner` | Namespaced | `runners/<n>.yaml` |
| `ModelRouter` | Namespaced | `routers/<n>.yaml` |
| `Scorer` | Namespaced | `scorers/<n>/scorer.md` |
| `Skill` | Namespaced | `skills/<n>/SKILL.md` |
| `FactoryWebhook` | Namespaced | `webhooks/<n>.yaml` |
| `BenchmarkSuite` | Namespaced | `benchmarks/<slug>/` |
| `AgentRun` | Namespaced | a run (imperative; created to start work) |
| `WorkerPool` | Namespaced | worker capacity declaration |

All namespaced. Nothing cluster-scoped except the CRDs themselves, so a team can own a
namespace without cluster-wide blast radius.

### `Factory`

```yaml
apiVersion: factory.dev/v1alpha1
kind: Factory
metadata:
  name: payments
  namespace: factory-payments
spec:
  displayName: payments-factory
  alias: payments
  codeForges: [GITHUB]
  repositories:
    - { codeForge: GITHUB, owner: acme, name: payments-service }
    - { codeForge: GITHUB, owner: acme, name: payments-docs, deferred: true }
  credentialStrategy: EXECUTOR
  agentDefaults:
    model: auto
    runner: linux-standard
    poolRef: { name: standard }
  inference:
    default: { provider: anthropic, credentialRef: anthropic-api-key }
    providers:
      anthropic: { kind: anthropic, credentialRef: anthropic-api-key }
      bedrock:   { kind: bedrock, region: us-west-2,
                   roleArn: arn:aws:iam::123456789012:role/factory-inference }
  pipeline:
    stages: [triage, planning, building, reviewing]
    agents: { triage: triage, planning: spec, building: implementer, reviewing: reviewer }
    approvals:
      spec:    { required: true, approvers: "role:editor" }
      handoff: { required: true, approvers: "role:user" }
    revisionLimit: 3
  selfImprovement:
    failedRunThreshold: 25
    staleFailureDays: 7
    reviewerType: admins
  secretRefs:                       # Kubernetes Secrets, by name
    - { name: sentry-auth-token, as: SENTRY_AUTH_TOKEN }
status:
  phase: Ready                      # Pending | Validating | Ready | Invalid | Degraded
  observedGeneration: 7
  resources: { agents: 5, automations: 3, runners: 2, scorers: 2 }
  conditions:
    - type: DefinitionValid
      status: "True"
      reason: Validated
      lastTransitionTime: "2026-10-12T19:04:11Z"
    - type: Ready
      status: "True"
      reason: Ready
      message: factoryd is serving this definition
```

### `FactoryAgent`

```yaml
apiVersion: factory.dev/v1alpha1
kind: FactoryAgent
metadata:
  name: reviewer
  namespace: factory-payments
spec:
  factoryRef: { name: payments }
  agentType: REVIEW                 # CUSTOM|FOREMAN|TRIAGE|SPEC|IMPLEMENT|REVIEW|VERIFY
  description: Adversarial code review. Advisory verdict; humans merge.
  model: auto-genius
  spawnableBy: [foreman]
  idleTimeoutMinutes: 15
  runner: linux-standard
  requiredRepos:
    - { codeForge: GITHUB, owner: acme, name: payments-service }
  secretRefs:
    - { name: sonar-token, as: SONAR_TOKEN }
  mcpServers:
    sentry:
      url: https://mcp.sentry.internal/sse
      headers:
        Authorization: { secretKeyRef: { name: sentry-mcp, key: token } }
  instructions: |
    # Review
    You review a diff adversarially…
  instructionsFrom:                 # alternative to inline: a ConfigMap key
    configMapKeyRef: { name: reviewer-instructions, key: agent.md }
status:
  phase: Ready
  effectiveConfig:                  # after inheritance, for debuggability
    harness: { type: warp-agent, model: auto-genius }
    pool: standard
```

`instructionsFrom` matters more than it looks: agent prompts are long Markdown, and
embedding them in a CR makes `kubectl get -o yaml` unreadable and ArgoCD diffs noisy.
A ConfigMap keeps prompts reviewable as files while the CR stays configuration.

`status.effectiveConfig` publishes the *result* of inheritance. Multi-level sparse
overrides ([03](03-definition-schema.md#inheritance)) are the single most confusing part
of this schema, so the operator computes and shows the answer rather than making operators
simulate it.

### `AgentRun`

The one imperative resource: create it to start work.

```yaml
apiVersion: factory.dev/v1alpha1
kind: AgentRun
metadata:
  generateName: hotfix-
  namespace: factory-payments
spec:
  factoryRef: { name: payments }
  agentRef:   { name: foreman }
  prompt: |
    The /health endpoint returns 500 after the 2026-10-11 deploy. Find the
    cause, fix it, add a regression test, and open a PR.
  priority: interactive             # interactive | pipeline | batch
  poolRef: { name: standard }
  externalRef: { provider: manual, id: INC-4471 }
  timeoutSeconds: 10800
status:
  phase: Running                    # Queued|Assigned|Running|AwaitingInput|Succeeded|Failed|Cancelled
  runId: run_01JA7Z…
  workItemId: wi_01JA7Z…
  workerId: k8s-prod
  executions: [{ id: exec_01JA7Z…, attempt: 1, state: running }]
  conditions: [{ type: Scheduled, status: "True" }]
  usage: { inputTokens: 184210, outputTokens: 9120, costCents: 212 }
  prUrls: ["https://github.com/acme/payments-service/pull/1182"]
```

Deleting an `AgentRun` cancels it (finalizer sends `task_cancellation` and waits for a
terminal message, with a bounded grace period). `kubectl delete` meaning "stop the agent"
is the behavior a Kubernetes operator expects, and the finalizer is what keeps it from
orphaning a running container.

### `WorkerPool`

```yaml
apiVersion: factory.dev/v1alpha1
kind: WorkerPool
metadata:
  name: standard
  namespace: factory-payments
spec:
  backend: kubernetes
  platform: { os: linux, arch: x86_64 }
  replicas: 2
  maxConcurrentTasks: 8
  labels: { tier: standard }
  harnessImages:
    warp-agent:  ghcr.io/acme/factory-harness-warp:1.4.0
    claude-code: ghcr.io/acme/factory-harness-claude:1.4.0
    codex:       ghcr.io/acme/factory-harness-codex:1.4.0
  kubernetesBackend:
    namespace: factory-runs
    defaultImage: ghcr.io/acme/ci-base:2026-10
    activeDeadlineSeconds: 28800
    workspaceSizeLimit: 20Gi
    unschedulableTimeout: 10m
    podTemplate:
      serviceAccountName: factory-task
      nodeSelector: { factory.dev/pool: standard }
status:
  connectedWorkers: 2
  inFlight: 3
  queueDepth: 0
  rejectRate1m: 0
```

The operator owns the worker Deployment for a `WorkerPool`, which is what makes capacity
declarative: scale a pool by editing `replicas`, not by finding the right Helm value.

### Validation

Three layers, each catching what the previous cannot:

1. **Structural** — OpenAPI v3 schemas on the CRDs, with `x-kubernetes-validations` (CEL)
   for intra-resource rules: exactly one of `model`/`harness`; `signatureScheme` present
   iff `authMode: signature`; `reviewerEmails` non-empty iff `reviewerType: custom`; at
   least one scorer label on each side of `passingScore`.
2. **Admission** — a validating webhook for cross-resource rules CEL cannot see: does
   `agentDefaults.runner` name an existing `Runner`? does an `Automation` target an
   existing `FactoryAgent`? is there exactly one `FOREMAN` per `Factory`? does a change
   weaken `pipeline.approvals` ([08](08-measure-and-self-improvement.md#guard-rails))?
3. **Reconcile** — the operator sets `DefinitionValid=False` with a reason for anything
   admission allowed but the control plane rejects, and **keeps serving the last valid
   generation**. Same atomicity guarantee as the Git path: a bad apply never leaves a
   factory half-configured.

## Helm chart

```
deploy/helm/factory/
├── Chart.yaml
├── values.yaml
├── crds/                 install-only CRDs (not under templates/)
└── templates/
    ├── render.yaml       includes the partials below
    ├── _helpers.tpl
    ├── _controlplane.tpl
    ├── _worker.tpl
    ├── _migrations.tpl
    ├── _dev.tpl
    └── _operator.tpl
```

### Values

```yaml
global:
  image: { registry: ghcr.io/polds, pullPolicy: IfNotPresent, tag: "" }  # tag: never "latest"
  imagePullSecrets: []   # optional; public ghcr.io/polds images need no pull secret

controlPlane:
  enabled: true
  replicas: 2
  externalUrl: https://factory.acme.internal
  resources:
    requests: { cpu: 500m, memory: 512Mi }
    limits:   { memory: 2Gi }
  ingress:
    enabled: true
    className: nginx
    host: factory.acme.internal
    tls: { secretName: factory-tls }
  database:
    # external Postgres strongly recommended in production
    existingSecret: factory-postgres          # keys: host, port, user, password, dbname
    sslMode: require
  objectStore:
    endpoint: https://s3.us-west-2.amazonaws.com
    bucket: acme-factory
    region: us-west-2
    existingSecret: factory-s3                # or irsa: true
    irsa: false
  auth:
    oidc:
      issuer: https://login.acme.com
      clientId: factory
      existingSecret: factory-oidc
  inference:
    providers:
      anthropic: { existingSecret: anthropic-api-key }
  telemetry:
    otlpEndpoint: http://otel-collector.observability.svc:4318

postgresql:
  enabled: false          # true runs an in-chart Postgres — dev/eval only
minio:
  enabled: false          # true runs an in-chart MinIO — dev/eval only

operator:
  enabled: false          # CRD mode
  installCRDs: false
  watchNamespaces: []     # empty = own namespace only
  admissionWebhook:
    enabled: true
    certManager: false       # self-signed serving cert; true selects cert-manager

workers:
  - name: standard
    enabled: true
    backend: kubernetes
    replicas: 2
    workerId: k8s-standard
    pool: standard
    maxConcurrentTasks: 8
    logLevel: info
    cleanup: true
    terminationGracePeriodSeconds: 600        # pod grace only; not a 600s task drain
    apiKeySecret: { name: factory-worker, key: FACTORY_API_KEY, create: false }
    resources:
      requests: { cpu: 100m, memory: 128Mi }
    nodeSelector: {}
    tolerations: []
    affinity: {}
    metrics: { enabled: true, exporter: prometheus, port: 9464 }
    kubernetesBackend:
      namespace: factory-runs
      defaultImage: ubuntu:22.04
      imagePullPolicy: IfNotPresent
      useImageVolumes: false
      preflightImage: busybox:1.36
      activeDeadlineSeconds: 28800
      ttlSecondsAfterFinished: 86400
      workspaceSizeLimit: 20Gi
      unschedulableTimeout: 10m
      extraAnnotations: { karpenter.sh/do-not-disrupt: "true" }
      podTemplate: {}
```

### Chart decisions

- **`image.tag` must be pinned.** The chart fails rendering on an empty tag rather than
  defaulting to `latest`, because a worker that silently changes version mid-incident is a
  bad afternoon.
- **Images publish to `ghcr.io/polds`.** The chart default registry is that
  namespace. Pass a 40-hex commit pin as `global.image.tag`. An empty tag or
  `latest` fails the render. The chart images are `ghcr.io/polds/factoryd`,
  `ghcr.io/polds/factory-operator`, and `ghcr.io/polds/oz-agent-worker`.
  Postgres and MinIO stay on their upstream registries.
  `.github/workflows/publish-images.yml` pushes those three images on main,
  tagged with that commit. `polds` is a GitHub user, so GitHub creates a new
  user package as private, and the workflow token cannot change visibility.
  After the first push to main, set each package public once (the page exists
  after that push):
  `https://github.com/users/polds/packages/container/factoryd/settings`,
  and the same page for `factory-operator` and `oz-agent-worker`. The
  visibility job fails until each package is public. An empty
  `global.image.registry` still renders an unscoped local name (the dev
  overlay). A null registry fails the render. `global.imagePullSecrets` stays
  empty unless the operator points the chart at a private registry.
- **In-chart Postgres and MinIO are opt-in and labelled dev/eval.** They exist so
  `helm install` works in five minutes; shipping them as defaults would quietly encourage
  stateful workloads nobody is backing up.
- **Migrations run as a pre-install/pre-upgrade hook Job** with the chart's own
  ServiceAccount, and the control plane refuses to start against an unmigrated schema.
- **Worker `terminationGracePeriodSeconds` defaults to 600, not 30.** That is the
  pod's grace. The worker process at `63dbb8a` does not drain for 600s: its
  `BackendShutdownTimeout` is 10s, and the Kubernetes backend's `Shutdown` preserves
  Jobs instead of waiting for them. The AgentRun finalizer's cancel grace is 120s.
- **Namespace-scoped RBAC for workers**, exactly the upstream permission set: `jobs`
  (`create|get|list|watch|patch|delete`), `pods` (`get|list|watch`), `pods/log` (`get`),
  `events` (`list`). Nothing cluster-scoped.
- **A preflight hook** runs the worker's own RBAC/admission check at install time, so a
  cluster policy that blocks root init containers fails the install rather than the first
  real run.
- **CRDs are install-only.** Helm does not upgrade CRDs; `factoryctl crds apply` handles
  them so a CRD schema change is an explicit, versioned step.
- **Task namespace is separate from the control-plane namespace** by default
  (`factory-runs` vs `factory`), so agent workloads can carry NetworkPolicy and
  admission policy that would be wrong for the control plane
  ([11](11-security-model.md#egress)).

### M7 applied

Shipped behavior where it differs from the sketch above:

- **D1.** The operator publishes a Factory through
  `PUT /api/v1/factory/{name}/definition` (generation plus files). A git-backed
  factory returns 409. An invalid tree returns `valid: false` and leaves the
  last good generation serving. The control plane is API-backed only when
  `FACTORY_DEFINITION_SOURCE=api` and there is no git URL. See
  [04](04-protocols-and-apis.md#factories-and-definitions).
  The status condition the operator sets is `Ready`
  (`internal/operator/factory.go:31`, `condReady`), not `ControlPlaneSynced`.
  When the definition is valid, `factoryStatus` sets that condition's reason
  to `Ready` and its message to `factoryd is serving this definition`
  (`internal/operator/factory.go:216`).
- **D2.** Deleting an AgentRun cancels the run and waits up to 120s
  (`cancelGrace` in `internal/operator/agentrun.go`). If the run is still not
  terminal, the condition is `CancelTimedOut` and the finalizer is removed.
  `spec` is immutable after create.
- **D6.** The chart is `templates/render.yaml` plus the `_*.tpl` partials, not
  one directory per component. Worker RBAC is copied from upstream
  `charts/oz-agent-worker` at `63dbb8a`, including `patch` on jobs.
- **D7.** `admissionWebhook.certManager` defaults to false
  (`deploy/helm/factory/values.yaml`). The operator rotates its own serving
  certificate. `certManager: true` is the cert-manager path.
- **D8.** `factoryctl convert` covers the definition tree, `--from-manifests`,
  and `--from-cluster`. AgentRun and WorkerPool are never converted.
- **D9.** A WorkerPool reconciler owns that pool's Deployment, ConfigMap, and
  RBAC. Chart-only mode still uses `workers[]` in values. The M7 exit uses the
  chart worker, not a WorkerPool manifest.
- **D10.** CRDs live in `deploy/helm/factory/crds/`. `operator.installCRDs` does
  not gate that directory (Helm installs it; Helm does not upgrade CRDs).
  `factoryctl crds apply` is the upgrade path.
- **Replicas.** Applied definitions live in Postgres, one source record per
  factory, so both replicas of one install serve both factories. Operator
  mode may set `controlPlane.replicas` above 1. Chart-only mode still
  defaults to 2 replicas. Helm rendering fails when `operator.enabled` is
  set, `controlPlane.definitionStore` is not `shared`, and either replicas
  is above 1 or autoscaling is on. The process does not see the replica
  count; the chart is the guard. The per-pod store is not a multi-replica
  configuration. An empty image tag or `latest` still fails the render.
  A factory applied before migration `0021` has no source row. GET and PUT
  for that factory fail closed until the operator re-applies it. That apply
  copies the process source only when the row is still absent.
  Leadership is one advisory lock per schema (`current_schema()` on the
  leader connection). The first rollout from current main changes that
  lock key, so old and new pods both lead during that one rollout. An
  upgrade that changes the schema does the same until the old pods are
  gone. Both may poll. A claim still takes the queue row with `FOR UPDATE
  SKIP LOCKED`, so the same run is not handed to two workers.
- **Values.** `values.yaml` has a `worker:` image default and a `workers:` list.
  `terminationGracePeriodSeconds: 600` is the pod grace described above, not a
  600s process drain.

### Fresh-cluster install

Install this chart on a new cluster with `global.image.tag` set to a pinned
tag. An empty tag or `latest` still fails the render, and the chart does not
name a repository, an issue key, or a role path. The operator supplies two
definition directories and a local role checkout for each factory. Each
factory's repository, issue key, ref prefix, and `budget.ceilingCents` are
read from those files. The open body is loaded from the checkout and the
pins. A missing checkout, or pins that do not match it, fails before helm.

`MODE=live ./spike/tf/run.sh` is that install. It refuses to run when the
cluster, the chart directory, the image tag, the values file, either
definition, either role checkout, the draft wait, or either factory key is
missing, and it does not fill those in from a fixture. `TF_VALUES` is the
operator values file. It sets the real hostnames, secret names, and
`FACTORY_GITHUB_TOKEN_MODE=app`. A render that still contains a chart
placeholder host, bucket, or image does not install. Helm waits for the
release, and the driver
waits for the rollout, before it opens a tree. After the open it activates
the root task and polls for the draft until the operator wait expires. The
driver prints one `draft <url>` line for each pull request. A response that
is not a draft, or a response with no URL, exits non-zero. The driver does
not merge, mark ready, label, review, or comment.

After both drafts exist, the same driver checks that each factory-scoped key
gets an empty 404 on the other factory's run, role-byte route, and secrets
route, and that a reserve against the other factory leaves that factory's
spent and reserved cents unchanged. It prints `tf live PASS` only when every
one of those checks ran and passed. A skipped check exits non-zero and does
not print that line. `FACTORY_API_KEY` is the admin key used to register
definitions. It is not the isolation actor. The live install is not part of
CI.

## Factory secrets

Factory secret values are not a process-wide `FACTORY_SECRET_<NAME>` map. The env key is `FACTORY_SECRET_<factoryID>__<NAME>`. The Helm Secret data key is `<factoryID>.<NAME>`. A slash is not a valid Secret key.

The chart's bootstrap factory does not have an id until factoryd creates it on first boot. Set `controlPlane.bootstrapSecrets` to a map of `NAME` to value. The chart stores those under `bootstrap.<NAME>` and injects `FACTORY_BOOTSTRAP_SECRET_<NAME>`. The bootstrap factory is the one whose declared name matches `controlPlane.bootstrapFactory` (`FACTORY_BOOTSTRAP_FACTORY`). When that value is empty, factoryd reads the name from the boot definition at `FACTORY_DEFINITION_PATH`. It copies the grant once, when that factory is created, including when the operator applies the definition through the API from a staging directory. The factory id is written once into `bootstrap_grant` (`singleton`, `factory_id`, `granted_at`). That table has no foreign key, so deleting the factory does not forget the grant and nothing is claimed again. A factory that already existed before the upgrade is not backfilled. A later factory, a rename onto the name, and a new row created after the original factory is deleted do not receive it. A process restart copies the grant back only when the stored id still exists. If that factory is gone, nothing is bound. An unprefixed `FACTORY_SECRET_<NAME>` does not resolve. `FACTORY_SECRET_ALLOWLIST` and `FACTORY_SECRET_MOUNT_DIR` stay configuration.

`controlPlane.factorySecrets` is the same map for factories whose ids are already known. `controlPlane.inference.defaultRates`, when set, is copied onto a factory at apply if that factory omits `inference.rates`. Reserve reads the copy frozen at open.

## Scan security (M10-S, opt-in)

G14/G18 **foundations** add optional Helm values only; defaults are unchanged:

| Value | Purpose |
| --- | --- |
| `controlPlane.secretProjection.enabled` | Projected Kubernetes secret files at `FACTORY_SECRET_MOUNT_DIR` for resolver mounts |
| `scanSecurity.enabled` | Emit synthetic enforcement helpers (NetworkPolicy template when egress is enabled) |
| `scanSecurity.egress.networkPolicy` | Baseline deny-metadata egress policy in task namespaces |

See [11-security-deployment.md](11-security-deployment.md). Helm template and kind smoke **do not** attest the live Docker acceptance host; M10-G owns that gate.

## GitOps

Both modes work under ArgoCD/Flux, with one caveat each:

- **Chart-only:** the chart is the app; the definition tree is a separate repo the control
  plane polls or receives webhooks for. Two sources, two review flows.
- **CRD mode:** manifests are the app, so the definition is reconciled by your existing
  GitOps controller and the operator only projects it. One review flow — which is the
  reason CRD mode exists.

In CRD mode, `AgentRun` resources are **not** managed by GitOps (they are imperative and
ephemeral); exclude them with an ignore rule, or ArgoCD will try to prune every finished
run.
