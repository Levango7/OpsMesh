// Command opsmesh-task-token generates the task-svc gRPC service credentials.
//
// Examples (run from the repository root):
//
//	go run ./cmd/opsmesh-task-token -mode secret
//	export TASK_SVC_GRPC_AUTH_SECRET=...          # value printed above
//	go run ./cmd/opsmesh-task-token -preset controlplane -tenant default
//	go run ./cmd/opsmesh-task-token -preset agent -tenant default -service-id agent-01
//
// The secret is read from the environment, never from command-line output, so
// set TASK_SVC_GRPC_AUTH_SECRET in your shell history carefully (or use -secret
// only in disposable local environments). Put the task-svc secret into the
// task-svc deployment and the two printed tokens into the controlplane and
// agent deployments respectively. Use a different secret per environment.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/pkg/auth"
)

var presets = map[string]string{
	// The controlplane creates/lists/cancels/approves tasks and participates in
	// task leader election. It does not receive agent claim/report permission.
	"controlplane": "task:read,task:write,task:approve,task:leader",
	// An enrolled agent may only claim and report its own tasks. The server
	// additionally checks tenant/agent ownership for those RPCs.
	"agent": "task:agent",
}

func main() {
	mode := flag.String("mode", "issue", "secret or issue")
	secret := flag.String("secret", os.Getenv("TASK_SVC_GRPC_AUTH_SECRET"), "task-svc gRPC signing secret (default: env TASK_SVC_GRPC_AUTH_SECRET)")
	preset := flag.String("preset", "", "permission preset: controlplane or agent")
	serviceID := flag.String("service-id", "", "service_id claim (required unless -preset=controlplane)")
	tenant := flag.String("tenant", "default", "tenant_id claim")
	permissions := flag.String("permissions", "", "comma-separated permissions (alternative to -preset)")
	ttl := flag.Duration("ttl", 24*time.Hour, "token lifetime")
	flag.Parse()

	if *mode == "secret" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			fmt.Fprintln(os.Stderr, "generate secret:", err)
			os.Exit(1)
		}
		fmt.Println(hex.EncodeToString(buf))
		return
	}
	if *mode != "issue" {
		fmt.Fprintln(os.Stderr, "-mode must be secret or issue")
		os.Exit(2)
	}
	perms := stringList(*permissions)
	if *preset != "" {
		p, ok := presets[*preset]
		if !ok {
			fmt.Fprintln(os.Stderr, "unknown preset:", *preset)
			os.Exit(2)
		}
		perms = stringList(p)
	}
	if *serviceID == "" && *preset == "controlplane" {
		*serviceID = "controlplane"
	}
	if *serviceID == "" || len(perms) == 0 || *tenant == "" {
		fmt.Fprintln(os.Stderr, "issue needs -service-id (or -preset=controlplane), -tenant and -permissions/-preset")
		os.Exit(2)
	}
	if *secret == "" {
		fmt.Fprintln(os.Stderr, "missing signing secret: set TASK_SVC_GRPC_AUTH_SECRET (generate one with -mode secret)")
		os.Exit(2)
	}
	token, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID: *serviceID, TenantID: *tenant, Permissions: perms,
		ExpiresAt: time.Now().Add(*ttl),
	}, *secret)
	if err != nil {
		fmt.Fprintln(os.Stderr, "issue token:", err)
		os.Exit(1)
	}
	fmt.Println(token)
}

func stringList(csv string) []string {
	var out []string
	for _, p := range strings.Split(csv, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
