package cli

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/alexremn/finalizer-doctor/internal/cluster"
	"github.com/alexremn/finalizer-doctor/internal/render"
)

// Execute builds the root command, runs it, and returns the process exit code.
func Execute() int {
	var code int
	root := newRootCmd(&code)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

func newRootCmd(code *int) *cobra.Command {
	o := Options{}
	var kubeconfig, kcontext, as string
	var asGroups, owners []string
	var timeout time.Duration

	cmd := &cobra.Command{
		Use:           "kubectl finalizer-doctor <target>",
		Short:         "Safely diagnose and clear finalizers on stuck-Terminating resources",
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !o.All {
				if len(args) != 1 {
					*code = 1
					return &InvalidInvocation{Msg: "exactly one <target> is required (or use --all)"}
				}
				o.Target = args[0]
			}
			if err := validate(o); err != nil {
				*code = 1
				return err
			}
			var err error
			if o.Owners, err = parseOwners(owners, o.All); err != nil {
				*code = 1
				return err
			}
			cfg, ns, err := restConfig(kubeconfig, kcontext, timeout, as, asGroups)
			if err != nil {
				*code = 1
				return err
			}
			client, err := cluster.NewFromConfig(cfg)
			if err != nil {
				*code = 1
				return err
			}
			o.ContextNamespace = ns // used without -n, as kubectl does
			o.ConnArgs = connArgs(kubeconfig, kcontext, as, asGroups)
			o.Warn = cmd.ErrOrStderr()
			if isTTY() {
				o.Prompt = func(explanation string) string {
					_, _ = fmt.Fprint(cmd.OutOrStdout(), explanation)
					_, _ = fmt.Fprint(cmd.ErrOrStderr(), "Type the resource name to confirm: ")
					line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
					return strings.TrimSpace(line)
				}
			}

			out, c, err := Run(cmd.Context(), client, o)
			*code = c
			_, _ = fmt.Fprint(cmd.OutOrStdout(), render.Printable(out))
			return err
		},
	}

	f := cmd.Flags()
	f.BoolVar(&o.All, "all", false, "scan the whole cluster for stuck objects (read-only)")
	f.BoolVar(&o.Apply, "apply", false, "enable mutation (default off -> dry-run/explain)")
	f.StringVar(&o.Confirm, "confirm", "", "proof-bound digest from the dry-run (required without a terminal)")
	f.StringVar(&o.Verdict, "verdict", "strict", "verdict strategy (strict is the only one)")
	_ = f.MarkDeprecated("verdict", "strict is the only verdict strategy; drop the flag")
	f.StringVarP(&o.Output, "output", "o", "human", "output format: human|json")
	_ = cmd.RegisterFlagCompletionFunc("output", cobra.FixedCompletions([]string{"human", "json"}, cobra.ShellCompDirectiveNoFileComp))
	f.StringVarP(&o.Namespace, "namespace", "n", "", "namespace for namespaced targets (default: the context's)")
	f.DurationVar(&o.MinAge, "min-age", 5*time.Minute, "with --all, skip objects that started deleting less than this long ago")
	f.StringVar(&kubeconfig, "kubeconfig", "", "path to the kubeconfig file")
	f.StringVar(&kcontext, "context", "", "kube context to use")
	f.StringVar(&as, "as", "", "user to impersonate")
	f.StringSliceVar(&asGroups, "as-group", nil, "group to impersonate; repeat for several")
	f.DurationVar(&timeout, "timeout", 30*time.Second, "per-API-call timeout")
	f.StringVar(&o.AuditFile, "audit-file", "", "also append the audit record to this file")
	f.StringArrayVar(&owners, "owner", nil, "finalizer=namespace/name: the Deployment, StatefulSet or DaemonSet that ran the controller of a finalizer this tool cannot attribute, e.g. after an operator was uninstalled; repeatable")

	cmd.AddCommand(newVersionCmd())
	return cmd
}

// parseOwners turns --owner finalizer=namespace/name values into a map.
func parseOwners(values []string, all bool) (map[string]string, error) {
	if len(values) > 0 && all {
		return nil, &InvalidInvocation{Msg: "--owner names the controller for one target; it cannot be combined with --all"}
	}
	owners := map[string]string{}
	for _, v := range values {
		fin, workload, ok := strings.Cut(v, "=")
		ns, name, _ := strings.Cut(workload, "/")
		if !ok || fin == "" || ns == "" || name == "" || strings.Contains(name, "/") {
			return nil, &InvalidInvocation{Msg: fmt.Sprintf("invalid --owner %q: want finalizer=namespace/name", v)}
		}
		if _, dup := owners[fin]; dup {
			return nil, &InvalidInvocation{Msg: fmt.Sprintf("--owner %s is given twice", fin)}
		}
		owners[fin] = workload
	}
	return owners, nil
}

// validate rejects bad flag combinations and values before any kubeconfig or
// cluster access, so a usage error is never masked by a connection error.
func validate(o Options) error {
	switch {
	case o.Apply && o.All:
		return errApplyWithAll
	case o.Verdict == "score":
		return &InvalidInvocation{Msg: "--verdict score was removed in v0.2.0: it never reached a different verdict than strict"}
	case o.Verdict != "strict":
		return &InvalidInvocation{Msg: fmt.Sprintf("invalid --verdict %q: strict is the only verdict strategy", o.Verdict)}
	case o.Output != "human" && o.Output != "json":
		return &InvalidInvocation{Msg: fmt.Sprintf("invalid --output %q: want human|json", o.Output)}
	case o.Apply && o.Output == "json":
		return &InvalidInvocation{Msg: "--output json is for the dry-run; --apply reports what it did as text"}
	}
	return nil
}

// restConfig loads the kubeconfig like kubectl, and returns the client config and
// the context's namespace ("default" if it sets none).
func restConfig(kubeconfig, kcontext string, timeout time.Duration, as string, asGroups []string) (*rest.Config, string, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfig != "" {
		rules.ExplicitPath = kubeconfig
	}
	overrides := &clientcmd.ConfigOverrides{}
	if kcontext != "" {
		overrides.CurrentContext = kcontext
	}
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
	cfg, err := loader.ClientConfig()
	if err != nil {
		return nil, "", fmt.Errorf("kube config: %w", err)
	}
	if len(asGroups) > 0 && as == "" {
		return nil, "", &InvalidInvocation{Msg: "--as-group needs --as"}
	}
	// Set on the result, not as an override: the in-cluster fallback ignores
	// overrides, and the run would silently keep the pod's own rights.
	if as != "" {
		cfg.Impersonate = rest.ImpersonationConfig{UserName: as, Groups: asGroups}
	}
	if timeout > 0 {
		cfg.Timeout = timeout // per-request timeout at the HTTP client level
	}
	cfg.QPS, cfg.Burst = 50, 300 // kubectl's limits; client-go's 5/s makes a scan take minutes
	// Don't print apiserver deprecation warnings for resources we only enumerate.
	cfg.WarningHandler = rest.NoWarnings{}
	ns, _, err := loader.Namespace()
	if err != nil {
		return nil, "", fmt.Errorf("kube config: %w", err)
	}
	return cfg, ns, nil
}

// isTTY asks the terminal driver: a ModeCharDevice check also matches /dev/null.
func isTTY() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}
