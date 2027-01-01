package controller

import (
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

const namespaceLabel, nameLabel = "namespace", "name"

// One series per Keycloak, served beside controller-runtime's own metrics. They
// repeat what the status says, so a pass that fails keeps the ready replicas and
// the readiness it saw last.
var (
	instanceReady = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "keycloak_operator_instance_ready",
		Help: "Whether the Ready condition of the Keycloak is True.",
	}, []string{namespaceLabel, nameLabel})
	instanceError = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "keycloak_operator_instance_error",
		Help: "Whether the HasErrors condition of the Keycloak is True.",
	}, []string{namespaceLabel, nameLabel})
	replicas = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "keycloak_operator_replicas",
		Help: "Servers of the Keycloak: those its spec asks for (state desired) and those ready (state ready).",
	}, []string{namespaceLabel, nameLabel, "state"})
)

func init() {
	metrics.Registry.MustRegister(instanceReady, instanceError, replicas)
}

func recordMetrics(kc *v2beta1.Keycloak, status v2beta1.KeycloakStatus) {
	gauge := func(on bool) float64 {
		if on {
			return 1
		}
		return 0
	}
	instanceReady.WithLabelValues(kc.Namespace, kc.Name).Set(gauge(isTrue(status.Conditions, v2beta1.ConditionReady)))
	instanceError.WithLabelValues(kc.Namespace, kc.Name).Set(gauge(isTrue(status.Conditions, v2beta1.ConditionHasErrors)))
	var ready int32
	if status.Instances != nil {
		ready = *status.Instances
	}
	replicas.WithLabelValues(kc.Namespace, kc.Name, "desired").Set(float64(instances(kc)))
	replicas.WithLabelValues(kc.Namespace, kc.Name, "ready").Set(float64(ready))
}

// forgetMetrics deletes the series of a Keycloak. A series stays at its last
// value until then, and an alert on it would never clear.
func forgetMetrics(keycloak types.NamespacedName) {
	labels := prometheus.Labels{namespaceLabel: keycloak.Namespace, nameLabel: keycloak.Name}
	instanceReady.DeletePartialMatch(labels)
	instanceError.DeletePartialMatch(labels)
	replicas.DeletePartialMatch(labels)
}
