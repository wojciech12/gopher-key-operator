package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// series returns the keycloak_operator series of a namespace, as the metrics
// endpoint gathers them.
func series(namespace string) map[string]float64 {
	families, err := metrics.Registry.Gather()
	Expect(err).NotTo(HaveOccurred())
	found := map[string]float64{}
	for _, family := range families {
		for _, m := range family.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			if labels[namespaceLabel] != namespace {
				continue
			}
			key := family.GetName() + "/" + labels[nameLabel]
			if state := labels["state"]; state != "" {
				key += "/" + state
			}
			found[key] = m.GetGauge().GetValue()
		}
	}
	return found
}

var _ = Describe("Keycloak metrics", func() {
	var (
		namespace string
		kc        *v2beta1.Keycloak
		r         *KeycloakReconciler
	)

	BeforeEach(func() {
		var err error
		namespace, err = newNamespace()
		Expect(err).NotTo(HaveOccurred())
		kc = sample(namespace)
		r = newReconciler()
		Expect(k8sClient.Create(ctx, kc)).To(Succeed())
	})

	pass := func() {
		_, err := reconcileKeycloak(r, kc)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(kc), kc)).To(Succeed())
	}
	want := func(ready, failed, desired, readyReplicas float64) map[string]float64 {
		return map[string]float64{
			"keycloak_operator_instance_ready/keycloak-sample":   ready,
			"keycloak_operator_instance_error/keycloak-sample":   failed,
			"keycloak_operator_replicas/keycloak-sample/desired": desired,
			"keycloak_operator_replicas/keycloak-sample/ready":   readyReplicas,
		}
	}
	// serve reports what the StatefulSet controller would: envtest runs none.
	serve := func() {
		sts := &appsv1.StatefulSet{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(kc), sts)).To(Succeed())
		sts.Status = appsv1.StatefulSetStatus{ObservedGeneration: sts.Generation, Replicas: 1, ReadyReplicas: 1}
		Expect(k8sClient.Status().Update(ctx, sts)).To(Succeed())
	}

	It("follows the status, and goes with the Keycloak", func() {
		pass()
		Expect(series(namespace)).To(Equal(want(0, 0, 1, 0)))
		serve()
		pass()
		Expect(series(namespace)).To(Equal(want(1, 0, 1, 1)))

		// A failed pass keeps the readiness seen last, as the status does.
		foreign := &corev1.Service{Name: "foreign", Namespace: namespace,
			Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}}
		Expect(k8sClient.Create(ctx, foreign)).To(Succeed())
		kc.Spec.HTTP.ServiceName = new("foreign")
		Expect(k8sClient.Update(ctx, kc)).To(Succeed())
		_, err := reconcileKeycloak(r, kc)
		Expect(err).To(HaveOccurred())
		Expect(series(namespace)).To(Equal(want(1, 1, 1, 1)))

		Expect(k8sClient.Delete(ctx, kc)).To(Succeed())
		_, err = reconcileKeycloak(r, kc)
		Expect(err).NotTo(HaveOccurred())
		Expect(series(namespace)).To(BeEmpty())
	})

	It("drops the series of a paused Keycloak", func() {
		pass()
		Expect(series(namespace)).NotTo(BeEmpty())
		kc.Annotations = map[string]string{v2beta1.PauseAnnotation: "true"}
		Expect(k8sClient.Update(ctx, kc)).To(Succeed())
		pass()
		Expect(series(namespace)).To(BeEmpty())
	})
})
