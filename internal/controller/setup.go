package controller

import (
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
)

// CacheOptions limits what the operator keeps in memory. Managed fields record who
// changed what. Nothing here needs them, and with thousands of entries they add up.
func CacheOptions(namespace string) cache.Options {
	return cache.Options{
		DefaultNamespaces: map[string]cache.Config{namespace: {}},
		DefaultTransform:  cache.TransformStripManagedFields(),
	}
}

// Setup registers all controllers.
func Setup(mgr ctrl.Manager, o *Options) error {
	if err := (&LibraryReconciler{Client: mgr.GetClient(), Options: o}).SetupWithManager(mgr); err != nil {
		return err
	}
	refused := &refusals{}
	if err := (&QueueReconciler{Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Options: o, Refused: refused}).SetupWithManager(mgr); err != nil {
		return err
	}
	if err := (&TranscodeReconciler{
		Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Options: o, Refused: refused,
		Events: mgr.GetEventRecorder("ffkube"),
	}).SetupWithManager(mgr); err != nil {
		return err
	}
	return (&FFmpegJobReconciler{
		Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Options: o, Refused: refused,
		Events: mgr.GetEventRecorder("ffkube"),
	}).SetupWithManager(mgr)
}
