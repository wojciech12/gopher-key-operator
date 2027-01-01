package controller

import (
	"context"
	"fmt"
	"slices"

	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/builders"
)

// ensureDisruptionBudget applies the operator's PodDisruptionBudget, unless
// someone else's covers a server: Kubernetes refuses every eviction of a pod
// that two budgets cover, so the operator then removes its own. podLabels are
// those of the pod template and of each pod there is, which can carry more.
func (r *KeycloakReconciler) ensureDisruptionBudget(ctx context.Context, kc *v2beta1.Keycloak,
	podLabels []labels.Set) error {
	ours := builders.DisruptionBudget(kc)
	budgets := &policyv1.PodDisruptionBudgetList{}
	if err := r.List(ctx, budgets, client.InNamespace(kc.Namespace)); err != nil {
		return fmt.Errorf("could not list PodDisruptionBudgets: %w", err)
	}
	for _, budget := range budgets.Items {
		if budget.Name == ours.Name && (metav1.IsControlledBy(&budget, kc) ||
			budget.Labels[managedByLabel] == ours.Labels[managedByLabel]) {
			// The API server refuses it beside maxUnavailable, and the apply
			// cannot remove what someone else set.
			if budget.Spec.MinAvailable != nil {
				err := r.Delete(ctx, &budget, client.Preconditions{UID: &budget.UID})
				if client.IgnoreNotFound(err) != nil {
					return fmt.Errorf("could not delete PodDisruptionBudget %s: %w", budget.Name, err)
				}
			}
			continue
		}
		selector, err := metav1.LabelSelectorAsSelector(budget.Spec.Selector)
		// Kubernetes leaves such a budget out when it evicts.
		if err != nil {
			continue
		}
		if slices.ContainsFunc(podLabels, func(pod labels.Set) bool { return selector.Matches(pod) }) {
			return r.deleteOwned(ctx, kc, ours.Name, &policyv1.PodDisruptionBudget{})
		}
	}
	_, err := r.serverSideApply(ctx, kc, ours)
	return err
}

// keycloaksBeside asks for a pass over every Keycloak in the object's
// namespace: a budget someone else made may cover the servers of any of them.
func (r *KeycloakReconciler) keycloaksBeside(ctx context.Context, obj client.Object) []reconcile.Request {
	keycloaks := &v2beta1.KeycloakList{}
	if err := r.List(ctx, keycloaks, client.InNamespace(obj.GetNamespace())); err != nil {
		// The next timed pass sees the budget.
		return nil
	}
	requests := make([]reconcile.Request, 0, len(keycloaks.Items))
	for _, kc := range keycloaks.Items {
		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&kc)})
	}
	return requests
}
