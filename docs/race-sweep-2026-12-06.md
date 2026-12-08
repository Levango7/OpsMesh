# Race Sweep — 2026-12-06 (touched packages)

## Environment
- OS: Windows amd64
- Go: go1.26.6 windows/amd64
- CGO_ENABLED=1
- gcc: msys64 ucrt64

## Command
go test -race ./pkg/tenant/... ./pkg/provision/... ./services/alert-svc/... ./services/aio-svc/... ./services/config-svc/... ./services/gpu-svc/... ./services/incident-svc/... ./services/log-svc/... ./services/portal-svc/... ./services/runbook-svc/... -count=1 -timeout 20m

## Results
| Package | Result |
|---|---|
| pkg/tenant | ok 5.994s |
| pkg/provision | ok 39.248s |
| alert-svc (11 pkgs) | all ok |
| aio-svc (9 pkgs) | all ok |
| config-svc (9 pkgs) | 8 ok; cmd no test files |
| gpu-svc (14 pkgs) | 12 ok; cmd + internal/models no test files |
| incident-svc (8 pkgs) | 7 ok; cmd no test files |
| log-svc (7 pkgs) | all ok |
| portal-svc (8 pkgs) | 7 ok; cmd no test files |
| runbook-svc (7 pkgs) | 6 ok; cmd no test files |

## Conclusion
- 0 `WARNING: DATA RACE`
- 0 `--- FAIL:`
- internal/controlplane full -race deferred (not run in this sweep)

## Addendum — 2026-12-08
- Command: `go test -race ./internal/controlplane/ -count=1 -timeout 30m`
- Result: `ok github.com/Levango7/OpsMesh/internal/controlplane 740.247s`
- WARNING: DATA RACE: none
- --- FAIL:: none

## Addendum — 2026-12-08 store
- Command: `go test -race ./internal/store/... -count=1 -timeout 25m`
- Result: exit 0, all ok
  - internal/store ok 106.737s
  - internal/store/aiutil ok 1.821s
  - internal/store/memory ok 531.686s
  - internal/store/model ok 4.545s
  - internal/store/multischema ok 250.856s
  - internal/store/sqlstore ok 24.990s
  - internal/store/storefail ok 2.288s
  - internal/store/storekit ok 5.658s
- WARNING: DATA RACE: none
- --- FAIL:: none

## Addendum — 2026-12-08 pkg + agent
- Command: `go test -race ./pkg/... -count=1 -timeout 25m`
- Result: exit 0, all ok (20 packages, slowest: pkg/provision 24.439s, pkg/shellquote 23.214s, pkg/secretcrypto 19.264s)
- Command: `go test -race ./internal/agent/... -count=1 -timeout 25m`
- Result: ok 83.659s
- WARNING: DATA RACE: none
- --- FAIL:: none

## Addendum — 2026-12-08 pkg + agent
- Command: `go test -race ./pkg/... -count=1 -timeout 25m`
- Result: exit 0, all ok (20 packages, slowest: pkg/provision 24.439s, pkg/shellquote 23.214s, pkg/secretcrypto 19.264s)
- Command: `go test -race ./internal/agent/... -count=1 -timeout 25m`
- Result: ok 83.659s
- WARNING: DATA RACE: none
- --- FAIL:: none

## Addendum — 2026-12-08 cmdb/k8slifecycle/ai/cost
- Command: `go test -race ./internal/cmdb/... ./internal/k8slifecycle/... ./internal/ai/... ./internal/cost/... -count=1 -timeout 25m`
- Result: exit 0, all 6 packages ok (cmdb 3.726s, k8slifecycle 1.325s, ai/agent 1.337s, ai/eval 1.303s, ai/gateway 1.295s, cost 1.233s)

## Addendum — 2026-12-08 remaining internal packages
- Command: `go test -race <70 remaining internal packages> -count=1 -timeout 25m`
- Result: exit 0; 62 ok, 8 no test files, 0 FAIL
- Slowest: controlplane/credentials 146.898s, controlplane/grpc 123.987s, gates 93.743s, controlplane/backup 78.068s, orchestration 62.676s, helm 46.340s
- WARNING: DATA RACE: none
- --- FAIL:: none
