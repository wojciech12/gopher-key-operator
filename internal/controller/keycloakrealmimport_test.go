package controller

// Each of these intents is from step 5 of the implementation plan.

import (
	"context"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

func newImport(namespace, keycloak, realm string) *v2beta1.KeycloakRealmImport {
	return &v2beta1.KeycloakRealmImport{
		Name: "realm", Namespace: namespace,
		Spec: v2beta1.KeycloakRealmImportSpec{KeycloakCRName: keycloak, Realm: apiextensionsv1.JSON{Raw: []byte(realm)}},
	}
}

func reconcileImport(imp *v2beta1.KeycloakRealmImport) error {
	r := &KeycloakRealmImportReconciler{Client: k8sClient, Scheme: scheme.Scheme}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(imp)})
	return err
}

var _ = Describe("KeycloakRealmImport Controller", func() {
	const password = `p"a\ss${word}<&>`
	var (
		ctx       = context.Background()
		namespace string
		kc        *v2beta1.Keycloak
		imp       *v2beta1.KeycloakRealmImport
	)

	key := func(name string) client.ObjectKey { return client.ObjectKey{Namespace: namespace, Name: name} }
	keycloakPass := func() {
		_, err := reconcileKeycloak(newReconciler(), kc)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, k8sClient.Get(ctx, key(kc.Name), kc)).To(Succeed())
	}
	// ready plays the StatefulSet controller, which envtest does not run.
	ready := func(replicas int32) {
		sts := &appsv1.StatefulSet{}
		ExpectWithOffset(1, k8sClient.Get(ctx, key(kc.Name), sts)).To(Succeed())
		sts.Status = appsv1.StatefulSetStatus{ObservedGeneration: sts.Generation, Replicas: replicas, ReadyReplicas: replicas}
		ExpectWithOffset(1, k8sClient.Status().Update(ctx, sts)).To(Succeed())
	}
	pass := func() {
		err := reconcileImport(imp)
		ExpectWithOffset(1, k8sClient.Get(ctx, key(imp.Name), imp)).To(Succeed())
		if !isTrue(imp.Status.Conditions, v2beta1.ConditionHasErrors) {
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
		}
	}
	// state returns which conditions are on, and every message.
	state := func() (on []string, messages string) {
		for _, c := range imp.Status.Conditions {
			if c.Status == metav1.ConditionTrue {
				on = append(on, c.Type)
			}
			messages += message(c)
		}
		return on, messages
	}
	job := func() (*batchv1.Job, error) {
		j := &batchv1.Job{}
		return j, k8sClient.Get(ctx, key(imp.Name), j)
	}
	noJob := func() {
		_, err := job()
		ExpectWithOffset(1, apierrors.IsNotFound(err)).To(BeTrue(), "there is a Job: %v", err)
	}
	mounted := func() *corev1.Secret {
		j, err := job()
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		volumes := j.Spec.Template.Spec.Volumes
		secret := &corev1.Secret{}
		ExpectWithOffset(1, k8sClient.Get(ctx, key(volumes[len(volumes)-1].Secret.SecretName), secret)).To(Succeed())
		return secret
	}
	create := func() { ExpectWithOffset(1, k8sClient.Create(ctx, imp)).To(Succeed()) }
	finish := func(succeeded, failed int32) {
		j, err := job()
		Expect(err).NotTo(HaveOccurred())
		// The least the API server accepts of a finished Job.
		now := metav1.Now()
		j.Status = batchv1.JobStatus{Succeeded: succeeded, Failed: failed, StartTime: &now}
		if succeeded > 0 {
			j.Status.CompletionTime = &now
			for _, kind := range []batchv1.JobConditionType{batchv1.JobSuccessCriteriaMet, batchv1.JobComplete} {
				j.Status.Conditions = append(j.Status.Conditions, batchv1.JobCondition{Type: kind, Status: corev1.ConditionTrue})
			}
		}
		Expect(k8sClient.Status().Update(ctx, j)).To(Succeed())
	}

	BeforeEach(func() {
		var err error
		namespace, err = newNamespace()
		Expect(err).NotTo(HaveOccurred())
		kc = sample(namespace)
		Expect(k8sClient.Create(ctx, kc)).To(Succeed())
		imp = newImport(namespace, kc.Name, `{"realm":"r","users":[{"password":"${PASSWORD}","note":"${role_uma}"}]}`)
		imp.Spec.Placeholders = map[string]v2beta1.Placeholder{"PASSWORD": {Secret: corev1.SecretKeySelector{Name: "user", Key: corev1.BasicAuthPasswordKey}}}
		Expect(k8sClient.Create(ctx, &corev1.Secret{Name: "user", Namespace: namespace,
			StringData: map[string]string{corev1.BasicAuthPasswordKey: password}})).To(Succeed())
	})

	It("waits for a ready replica, then creates the Job and the realm's Secret", func() {
		create()
		for _, step := range []func(){func() {}, keycloakPass, func() { ready(0) }} {
			step()
			pass()
			noJob()
			on, messages := state()
			Expect(on).To(BeEmpty())
			Expect(messages).To(ContainSubstring("Waiting for"))
		}

		ready(1)
		pass()
		on, _ := state()
		Expect(on).To(Equal([]string{v2beta1.ConditionStarted}))
		secret := mounted()
		Expect(string(secret.Data["realm.json"])).To(Equal(`{"realm":"r","users":[{"note":"${role_uma}","password":"p\"a\\ss${word}<&>"}]}`))
		Expect(metav1.IsControlledBy(secret, imp)).To(BeTrue())
		j, err := job()
		Expect(err).NotTo(HaveOccurred())
		Expect(metav1.IsControlledBy(j, imp)).To(BeTrue())
	})

	// A Job's pod template cannot change, so a second apply with a new image
	// would be refused.
	It("changes neither the Job nor its Secret after an edit and a new image", func() {
		create()
		keycloakPass()
		ready(1)
		pass()
		made, err := job()
		Expect(err).NotTo(HaveOccurred())
		secret := mounted()

		imp.Spec.Realm.Raw = []byte(`{"realm":"other"}`)
		Expect(k8sClient.Update(ctx, imp)).To(Succeed())
		kc.Spec.Image = new(imageTwo)
		Expect(k8sClient.Update(ctx, kc)).To(Succeed())
		keycloakPass()
		ready(0)
		keycloakPass()
		ready(1)
		Expect(reconcileImport(imp)).To(Succeed())

		now, err := job()
		Expect(err).NotTo(HaveOccurred())
		Expect(now.ResourceVersion).To(Equal(made.ResourceVersion))
		Expect(mounted().ResourceVersion).To(Equal(secret.ResourceVersion))
		secrets := &corev1.SecretList{}
		Expect(k8sClient.List(ctx, secrets, client.InNamespace(namespace))).To(Succeed())
		// The user's, the admin's, the hash key and the realm's.
		Expect(secrets.Items).To(HaveLen(4))
	})

	// A changed cache file stops all pods while the spec stays the same.
	It("starts no import while an update holds the StatefulSet at zero", func() {
		file := &corev1.ConfigMap{Name: cacheName, Namespace: namespace, Data: map[string]string{cacheXML: "one"}}
		Expect(k8sClient.Create(ctx, file)).To(Succeed())
		kc.Spec.Cache = &v2beta1.CacheSpec{ConfigMapFile: &corev1.ConfigMapKeySelector{Name: cacheName, Key: cacheXML}}
		Expect(k8sClient.Update(ctx, kc)).To(Succeed())
		create()
		keycloakPass()
		ready(1)
		file.Data[cacheXML] = "two"
		Expect(k8sClient.Update(ctx, file)).To(Succeed())
		keycloakPass()
		// The scale to zero is seen while the old pod is still there and ready.
		ready(1)
		sts := &appsv1.StatefulSet{}
		Expect(k8sClient.Get(ctx, key(kc.Name), sts)).To(Succeed())
		Expect(*sts.Spec.Replicas).To(BeZero())
		Expect(sts.Status.ReadyReplicas).To(BeEquivalentTo(1))

		pass()
		noJob()
	})

	// Until the operator has applied the new image, the old one looks ready.
	It("starts no import from a StatefulSet of an earlier spec", func() {
		create()
		keycloakPass()
		ready(1)
		kc.Spec.Image = new(imageTwo)
		Expect(k8sClient.Update(ctx, kc)).To(Succeed())
		pass()
		noJob()
	})

	It("refuses a placeholder value that is not text", func() {
		user := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, key("user"), user)).To(Succeed())
		user.Data[corev1.BasicAuthPasswordKey] = []byte{'p', 0xff}
		Expect(k8sClient.Update(ctx, user)).To(Succeed())
		create()
		pass()
		_, messages := state()
		Expect(messages).To(Equal("key password of Secret user is not UTF-8 text"))
	})

	It("refuses a name the Job cannot have", func() {
		imp.Name = strings.Repeat("a", 64)
		Expect(k8sClient.Create(ctx, imp)).To(MatchError(ContainSubstring("at most 63 characters")))
	})

	It("is done when the Job succeeded, and never imports again", func() {
		create()
		keycloakPass()
		ready(1)
		pass()
		finish(1, 0)
		pass()
		on, _ := state()
		Expect(on).To(Equal([]string{v2beta1.ConditionDone}))

		j, err := job()
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Delete(ctx, j, client.PropagationPolicy(metav1.DeletePropagationBackground))).To(Succeed())
		pass()
		noJob()
	})

	It("reports a failed Job without the realm's content", func() {
		create()
		keycloakPass()
		ready(1)
		pass()
		finish(0, 1)
		pass()
		on, messages := state()
		Expect(on).To(Equal([]string{v2beta1.ConditionStarted, v2beta1.ConditionHasErrors}))
		Expect(messages).To(Equal("A run of the import Job failed, see the log of Job realm"))
	})

	It("reports a missing Secret or key, and imports once it is there", func() {
		imp.Spec.Placeholders["PASSWORD"] = v2beta1.Placeholder{Secret: corev1.SecretKeySelector{Name: "late", Key: corev1.BasicAuthPasswordKey}}
		create()
		keycloakPass()
		ready(1)
		for _, step := range []struct {
			data map[string]string
			want string
		}{
			{nil, "could not read Secret late for placeholder PASSWORD"},
			{map[string]string{"other": password}, "the Secret late has no key password for placeholder PASSWORD"},
		} {
			if step.data != nil {
				Expect(k8sClient.Create(ctx, &corev1.Secret{Name: "late", Namespace: namespace, StringData: step.data})).To(Succeed())
			}
			pass()
			noJob()
			on, messages := state()
			Expect(on).To(Equal([]string{v2beta1.ConditionHasErrors}))
			Expect(messages).To(ContainSubstring(step.want))
			Expect(messages).NotTo(ContainSubstring(password))
		}

		late := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, key("late"), late)).To(Succeed())
		late.Data = map[string][]byte{corev1.BasicAuthPasswordKey: []byte(password)}
		Expect(k8sClient.Update(ctx, late)).To(Succeed())
		pass()
		on, _ := state()
		Expect(on).To(Equal([]string{v2beta1.ConditionStarted}))
	})

	// The limit is the API server's: a Secret of 1,048,576 bytes is accepted and
	// one byte more is refused.
	It("imports a realm of 1 MiB, and reports the size of a larger one", func() {
		sized := func(bytes int) string {
			return `{"a":"` + strings.Repeat("a", bytes-len(`{"a":"","realm":"r"}`)) + `","realm":"r"}`
		}
		imp = newImport(namespace, kc.Name, sized(1_048_577))
		create()
		keycloakPass()
		ready(1)
		pass()
		noJob()
		on, messages := state()
		Expect(on).To(Equal([]string{v2beta1.ConditionHasErrors}))
		Expect(messages).To(Equal("the realm is 1048577 bytes, above the limit of 1048576 bytes of a Secret"))

		imp.Spec.Realm.Raw = []byte(sized(1_048_576))
		Expect(k8sClient.Update(ctx, imp)).To(Succeed())
		pass()
		Expect(mounted().Data["realm.json"]).To(HaveLen(1_048_576))
	})

	It("leaves a Job of its name that someone else made", func() {
		theirs := &batchv1.Job{Name: imp.Name, Namespace: namespace, Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "c", Image: "i"}}},
		}}}
		Expect(k8sClient.Create(ctx, theirs)).To(Succeed())
		create()
		pass()
		on, messages := state()
		Expect(on).To(Equal([]string{v2beta1.ConditionHasErrors}))
		Expect(messages).To(Equal("the Job realm exists and was not made for this import"))
	})
})
