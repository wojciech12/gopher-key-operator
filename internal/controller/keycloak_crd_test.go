package controller

import (
	"context"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	apiyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

var _ = Describe("Keycloak CRD", func() {
	ctx := context.Background()

	parsed := func(manifest string) map[string]any {
		m := map[string]any{}
		// Whole numbers as int64, as the API server returns them.
		Expect(apiyaml.Unmarshal([]byte(manifest), &m)).To(Succeed())
		return m
	}

	// Unstructured, because the Go types would send empty names and lists that
	// a user's manifest does not have.
	create := func(name, spec string) (*unstructured.Unstructured, error) {
		kc := &unstructured.Unstructured{}
		Expect(yaml.Unmarshal([]byte(`
apiVersion: k8s.keycloak.org/v2beta1
kind: Keycloak
metadata:
  name: `+name+`
  namespace: default
spec:`+spec), &kc.Object)).To(Succeed())
		err := k8sClient.Create(ctx, kc, client.FieldValidation("Strict"))
		if err == nil {
			DeferCleanup(func() { Expect(k8sClient.Delete(ctx, kc)).To(Succeed()) })
		}
		return kc, err
	}

	// As in the official CRD: the operator completes the template, and
	// generateEmbeddedObjectMeta keeps its labels and annotations.
	It("keeps a partial unsupported.podTemplate as written", func() {
		kc, err := create("partial-template", `
  unsupported:
    podTemplate:
      metadata:
        labels: {team: identity}
        annotations: {note: kept}
      spec:
        containers:
        - volumeMounts:
          - {name: extra, mountPath: /extra}
        volumes:
        - {name: extra, emptyDir: {}}`)
		Expect(err).NotTo(HaveOccurred())

		template, _, err := unstructured.NestedMap(kc.Object, "spec", "unsupported", "podTemplate")
		Expect(err).NotTo(HaveOccurred())
		Expect(template).To(Equal(parsed(`
metadata:
  labels: {team: identity}
  annotations: {note: kept}
spec:
  containers:
  - volumeMounts:
    - {name: extra, mountPath: /extra}
  volumes:
  - {name: extra, emptyDir: {}}`)))

		_, err = create("template-without-containers", `
  unsupported:
    podTemplate:
      spec: {priorityClassName: high}`)
		Expect(err).NotTo(HaveOccurred())
	})

	It("keeps false apart from not set", func() {
		off, err := create("switched-off", `
  ingress: {enabled: false}
  networkPolicy: {enabled: false}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(off.Object["spec"]).To(Equal(parsed(`
instances: 1
ingress: {enabled: false}
networkPolicy: {enabled: false}`)))

		unset, err := create("not-set", `
  ingress: {}
  networkPolicy: {}
  update: {}`)
		Expect(err).NotTo(HaveOccurred())
		// The last two defaults are the official CRD's; the official operator
		// writes instances itself, which plan step 3 leaves to the CRD.
		Expect(unset.Object["spec"]).To(Equal(parsed(`
instances: 1
ingress: {}
networkPolicy: {enabled: true}
update: {strategy: RecreateOnImageChange}`)))
	})

	// Plan step 3: image is one word. Another value would stop the running
	// server and then fail to start.
	It("refuses an empty or padded image", func() {
		for i, image := range []string{`""`, `" "`, `" keycloak:one"`, `"keycloak:one "`} {
			_, err := create("bad-image-"+strconv.Itoa(i), `
  image: `+image)
			Expect(err).To(MatchError(ContainSubstring("spec.image")), image)
		}
	})

	// Plan step 4: other update strategies are refused by the CRD.
	It("refuses another update strategy", func() {
		_, err := create("auto-update", `
  update: {strategy: Auto}`)
		Expect(err).To(MatchError(ContainSubstring(`Unsupported value: "Auto"`)))
	})
})
