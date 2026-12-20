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
	var kubeconfig, kcontext string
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
			client, err := buildClient(kubeconfig, kcontext, timeout)
			if err != nil {
				*code = 1
				return err
			}
			o.Interactive = isTTY()
			o.Warn = cmd.ErrOrStderr()

			// Interactive apply: show the fresh dry-run and, only if it found the
			// target stuck, require the typed name. Otherwise the apply below refuses
			// or errors by itself: without a typed name the gate never authorizes.
			if o.Apply && o.Interactive {
				dry := o
				dry.Apply = false
				dry.Interactive = false
				if dout, dcode, derr := Run(cmd.Context(), client, dry); derr == nil && dcode == 2 {
					_, _ = fmt.Fprint(cmd.OutOrStdout(), dout)
					_, _ = fmt.Fprint(cmd.ErrOrStderr(), "Type the resource name to confirm: ")
					line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
					o.TypedName = strings.TrimSpace(line)
				}
			}

			out, c, err := Run(cmd.Context(), client, o)
			*code = c
			_, _ = fmt.Fprint(cmd.OutOrStdout(), out)
			return err
		},
	}

	f := cmd.Flags()
	f.BoolVar(&o.All, "all", false, "scan the whole cluster for stuck objects (read-only)")
	f.BoolVar(&o.Apply, "apply", false, "enable mutation (default off -> dry-run/explain)")
	f.StringVar(&o.Confirm, "confirm", "", "proof-bound digest from the dry-run (required for non-interactive apply)")
	f.StringVar(&o.Verdict, "verdict", "strict", "verdict strategy: strict|score")
	f.StringVar(&o.Output, "output", "human", "output format: human|json")
	f.StringVarP(&o.Namespace, "namespace", "n", "", "namespace for namespaced targets")
	f.StringVar(&kubeconfig, "kubeconfig", "", "path to the kubeconfig file")
	f.StringVar(&kcontext, "context", "", "kube context to use")
	f.DurationVar(&timeout, "timeout", 30*time.Second, "per-API-call timeout")
	f.StringVar(&o.AuditFile, "audit-file", "", "also append the audit record to this file")

	cmd.AddCommand(newVersionCmd())
	return cmd
}

// validate rejects bad flag combinations and values before any kubeconfig or
// cluster access, so a usage error is never masked by a connection error.
func validate(o Options) error {
	switch {
	case o.Apply && o.All:
		return errApplyWithAll
	case o.Verdict != "strict" && o.Verdict != "score":
		return &InvalidInvocation{Msg: fmt.Sprintf("invalid --verdict %q: want strict|score", o.Verdict)}
	case o.Output != "human" && o.Output != "json":
		return &InvalidInvocation{Msg: fmt.Sprintf("invalid --output %q: want human|json", o.Output)}
	}
	return nil
}

func buildClient(kubeconfig, kcontext string, timeout time.Duration) (cluster.Client, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfig != "" {
		rules.ExplicitPath = kubeconfig
	}
	overrides := &clientcmd.ConfigOverrides{}
	if kcontext != "" {
		overrides.CurrentContext = kcontext
	}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kube config: %w", err)
	}
	if timeout > 0 {
		cfg.Timeout = timeout // per-request timeout at the HTTP client level
	}
	cfg.QPS, cfg.Burst = 50, 300 // kubectl's limits; client-go's 5/s makes a scan take minutes
	// Don't print apiserver deprecation warnings for resources we only enumerate.
	cfg.WarningHandler = rest.NoWarnings{}
	return cluster.NewFromConfig(cfg)
}

// isTTY asks the terminal driver: a ModeCharDevice check also matches /dev/null.
func isTTY() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}
