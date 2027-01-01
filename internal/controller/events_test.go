/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// recorded empties the recorder and returns the reasons of its Events, in the
// order they were recorded.
func recorded(recorder *events.FakeRecorder) []string {
	var reasons []string
	for {
		select {
		case e := <-recorder.Events:
			reasons = append(reasons, strings.Fields(e)[1])
		default:
			return reasons
		}
	}
}

// Each transition is passed over several times and records its Events once.
var _ = Describe("Events", func() {
	ctx := context.Background()
	var recorder *events.FakeRecorder

	BeforeEach(func() { recorder = events.NewFakeRecorder(100) })

	// passes reconciles obj three times and returns what was recorded.
	passes := func(r interface {
		Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
	}, obj client.Object) []string {
		for range 3 {
			// A failing pass returns its error; the Events are what is checked.
			_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
		}
		return recorded(recorder)
	}

	It("records each change of a Keycloak once", func() {
		namespace, err := newNamespace()
		Expect(err).NotTo(HaveOccurred())
		kc := sample(namespace)
		Expect(k8sClient.Create(ctx, kc)).To(Succeed())
		r := newReconciler()
		r.Recorder = recorder

		// play reports what the StatefulSet controller would. behind says that
		// it has not seen the latest spec yet.
		play := func(behind int64, pods, ready int32, current, next string) {
			sts := &appsv1.StatefulSet{}
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(kc), sts)).To(Succeed())
			sts.Status = appsv1.StatefulSetStatus{ObservedGeneration: sts.Generation - behind, Replicas: pods,
				ReadyReplicas: ready, CurrentRevision: current, UpdateRevision: next}
			Expect(k8sClient.Status().Update(ctx, sts)).To(Succeed())
		}
		update := func(change func()) {
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(kc), kc)).To(Succeed())
			change()
			Expect(k8sClient.Update(ctx, kc)).To(Succeed())
		}

		Expect(passes(r, kc)).To(BeEmpty())
		play(0, 1, 1, "a", "a")
		Expect(passes(r, kc)).To(Equal([]string{"Ready"}))

		// A change of the image stops the servers, then starts the new ones.
		update(func() { kc.Spec.Image = new("quay.io/keycloak/keycloak:26.8.3") })
		Expect(passes(r, kc)).To(Equal([]string{"UpdateStarted", "NotReady"}))
		play(0, 0, 0, "a", "a")
		Expect(passes(r, kc)).To(BeEmpty())
		// The StatefulSet controller has not seen the new servers yet: nothing
		// shows an update, and it has not finished.
		play(1, 0, 0, "a", "a")
		Expect(passes(r, kc)).To(BeEmpty())
		play(0, 1, 0, "a", "b")
		Expect(passes(r, kc)).To(BeEmpty())
		play(0, 1, 1, "b", "b")
		Expect(passes(r, kc)).To(Equal([]string{"UpdateFinished", "Ready"}))

		// A rolling update, as of a changed Secret.
		play(0, 1, 1, "b", "c")
		Expect(passes(r, kc)).To(Equal([]string{"UpdateStarted"}))
		play(0, 1, 1, "c", "c")
		Expect(passes(r, kc)).To(Equal([]string{"UpdateFinished"}))

		for _, name := range []string{"foreign-one", "foreign-two"} {
			Expect(k8sClient.Create(ctx, &corev1.Service{Name: name, Namespace: namespace,
				Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}})).To(Succeed())
			update(func() { kc.Spec.HTTP.ServiceName = new(name) })
			Expect(passes(r, kc)).To(Equal([]string{"ReconcileFailed"}))
		}
	})

	It("records a realm import that failed and finished once", func() {
		namespace, err := newNamespace()
		Expect(err).NotTo(HaveOccurred())
		kc := sample(namespace)
		Expect(k8sClient.Create(ctx, kc)).To(Succeed())
		imp := newImport(namespace, kc.Name, `{"realm":"r","id":"${ID}"}`)
		imp.Spec.Placeholders = map[string]v2beta1.Placeholder{"ID": {Secret: corev1.SecretKeySelector{Name: "import-id", Key: "id"}}}
		Expect(k8sClient.Create(ctx, imp)).To(Succeed())
		r := &KeycloakRealmImportReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: recorder}

		Expect(passes(r, imp)).To(Equal([]string{"ReconcileFailed"}))
		Expect(k8sClient.Create(ctx, &corev1.Secret{Name: "import-id", Namespace: namespace,
			StringData: map[string]string{"id": "n"}})).To(Succeed())
		Expect(passes(r, imp)).To(BeEmpty())
		_, err = reconcileKeycloak(newReconciler(), kc)
		Expect(err).NotTo(HaveOccurred())
		sts := &appsv1.StatefulSet{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(kc), sts)).To(Succeed())
		sts.Status = appsv1.StatefulSetStatus{ObservedGeneration: sts.Generation, Replicas: 1, ReadyReplicas: 1}
		Expect(k8sClient.Status().Update(ctx, sts)).To(Succeed())
		Expect(passes(r, imp)).To(BeEmpty())

		job := &batchv1.Job{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(imp), job)).To(Succeed())
		now := metav1.Now()
		job.Status = batchv1.JobStatus{Failed: 1, StartTime: &now}
		Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())
		Expect(passes(r, imp)).To(Equal([]string{"RealmImportFailed"}))
		job.Status.Succeeded, job.Status.CompletionTime = 1, &now
		for _, kind := range []batchv1.JobConditionType{batchv1.JobSuccessCriteriaMet, batchv1.JobComplete} {
			job.Status.Conditions = append(job.Status.Conditions, batchv1.JobCondition{Type: kind, Status: corev1.ConditionTrue})
		}
		Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())
		Expect(passes(r, imp)).To(Equal([]string{"RealmImported"}))
	})

	// A lasting failure can name another port and time in every pass.
	It("records a failure whose text differs only in ports and times once", func() {
		fake := newFakeKeycloak(nil)
		DeferCleanup(fake.server.Close)
		rig, err := newClientRig(fake, nil)
		Expect(err).NotTo(HaveOccurred())
		res := rig.resource(webApp)
		Expect(k8sClient.Create(ctx, res)).To(Succeed())
		port := 40000
		r := &KeycloakOIDCClientReconciler{Client: k8sClient, Scheme: scheme.Scheme, Recorder: recorder,
			Dial: func(context.Context, string, string) (net.Conn, error) {
				port++
				return nil, fmt.Errorf("read tcp 10.0.0.1:%d->10.0.0.2:8443: reset at %s",
					port, time.Now().Format(time.RFC3339Nano))
			}}

		Expect(passes(r, res)).To(Equal([]string{"ClientNotWritten"}))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(res), res)).To(Succeed())
		Expect(message(res.Status.Conditions[0])).To(ContainSubstring(fmt.Sprintf(":%d->", port)))
	})

	It("records a client written and refused once", func() {
		fake := newFakeKeycloak(nil)
		DeferCleanup(fake.server.Close)
		rig, err := newClientRig(fake, nil)
		Expect(err).NotTo(HaveOccurred())
		res := rig.resource(webApp)
		Expect(k8sClient.Create(ctx, res)).To(Succeed())
		r := &KeycloakOIDCClientReconciler{Client: k8sClient, Scheme: scheme.Scheme, Dial: fake.dial, Recorder: recorder}

		Expect(passes(r, res)).To(Equal([]string{"ClientWritten"}))
		Expect(rig.ready(0)).To(Succeed())
		Expect(passes(r, res)).To(Equal([]string{"ClientNotWritten"}))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(res), res)).To(Succeed())
		Expect(k8sClient.Delete(ctx, res)).To(Succeed())
		// The same reason as before, now about the deletion, is no new reason.
		Expect(passes(r, res)).To(BeEmpty())
		fake.do(func() { fake.fail["DELETE"] = failure{status: 500, text: "broken"} })
		Expect(rig.ready(1)).To(Succeed())
		Expect(passes(r, res)).To(Equal([]string{"ClientNotDeleted"}))
	})
})
