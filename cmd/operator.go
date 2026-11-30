package cmd

import (
	"net/http"
	"time"

	yahbaapi "github.com/rnemeth90/yahba/api/v1alpha1"
	"github.com/rnemeth90/yahba/internal/operator"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

var operatorCmd = &cobra.Command{
	Use:   "operator",
	Short: "Run the YAHBA Kubernetes operator",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctrl.SetLogger(zap.New())

		scheme := runtime.NewScheme()
		utilruntime.Must(clientgoscheme.AddToScheme(scheme))
		utilruntime.Must(yahbaapi.AddToScheme(scheme))

		restConfig, err := ctrl.GetConfig()
		if err != nil {
			return err
		}
		manager, err := ctrl.NewManager(restConfig, ctrl.Options{
			Scheme:                 scheme,
			Metrics:                metricsserver.Options{BindAddress: "0"},
			HealthProbeBindAddress: ":8081",
		})
		if err != nil {
			return err
		}
		reconciler := &operator.YahbaRunReconciler{
			Client:     manager.GetClient(),
			Scheme:     manager.GetScheme(),
			HTTPClient: &http.Client{Timeout: 5 * time.Second},
			Recorder:   manager.GetEventRecorderFor("yahba-operator"),
		}
		if err := reconciler.SetupWithManager(manager); err != nil {
			return err
		}
		if err := manager.AddHealthzCheck("healthz", healthz.Ping); err != nil {
			return err
		}
		if err := manager.AddReadyzCheck("readyz", healthz.Ping); err != nil {
			return err
		}
		return manager.Start(ctrl.SetupSignalHandler())
	},
}

func init() {
	rootCmd.AddCommand(operatorCmd)
}
