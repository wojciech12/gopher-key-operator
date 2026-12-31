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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/internal/builders"
)

const (
	cacheVarPrefix = "KC_CACHE"
	cacheFileVar   = "KC_CACHE_CONFIG_FILE"
	// The file Keycloak reads when none is named.
	defaultCacheFile = "cache-ispn.xml"
)

// cacheHash covers what decides whether servers find each other, as the server
// container gets it, whichever part of the spec it came from: the KC_CACHE
// variables, and the volume that holds the cache file, each with the content of
// the Secrets and ConfigMaps behind it. Cache settings in the container's
// arguments or in JAVA_OPTS variables are not covered.
//
// It returns "" while a required object or key behind them is missing: the
// settings are then unknown, not changed. No new pod can start meanwhile.
func (r *KeycloakReconciler) cacheHash(ctx context.Context, namespace string, pod *corev1.PodSpec) (string, error) {
	server := &pod.Containers[0]
	variables, missing, err := r.cacheVariables(ctx, namespace, server)
	if err != nil {
		return "", err
	}
	file := variables[cacheFileVar]
	if file == "" {
		file = defaultCacheFile
	}
	if !path.IsAbs(file) {
		file = path.Join(builders.ConfigFolder, file)
	}

	// The deepest mount over the file is the one the server reads it from.
	var mount corev1.VolumeMount
	for _, m := range server.VolumeMounts {
		at := path.Clean(m.MountPath)
		if (file == at || strings.HasPrefix(file, at+"/")) && len(at) > len(mount.MountPath) {
			mount = m
			mount.MountPath = at
		}
	}
	var sources []any
	for _, v := range pod.Volumes {
		if mount.Name == "" || v.Name != mount.Name {
			continue
		}
		sources = append(sources, mount, withoutOptional(v))
		for _, ref := range volumeObjects(v) {
			data, err := r.data(ctx, namespace, ref.name, ref.kind.DeepCopyObject().(client.Object))
			if err != nil {
				return "", err
			}
			missing = missing || ref.missingFrom(data)
			sources = append(sources, data)
		}
	}
	if missing {
		return "", nil
	}

	// JSON writes map keys in order.
	b, err := json.Marshal([]any{variables, sources})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// cacheVariables returns the values of the container's KC_CACHE variables, and
// whether something required for them is missing. It fills every variable as
// the kubelet does, since $(NAME) may refer to any earlier one: env wins over
// envFrom, and a later envFrom over an earlier.
func (r *KeycloakReconciler) cacheVariables(ctx context.Context, namespace string, server *corev1.Container) (
	map[string]string, bool, error) {
	values := map[string]string{}
	// The variables whose value needs something that is not there.
	lost := map[string]bool{}
	missing := false
	for _, from := range server.EnvFrom {
		var data map[string][]byte
		var optional *bool
		var err error
		switch {
		case from.ConfigMapRef != nil:
			optional = from.ConfigMapRef.Optional
			data, err = r.data(ctx, namespace, from.ConfigMapRef.Name, &corev1.ConfigMap{})
		case from.SecretRef != nil:
			optional = from.SecretRef.Optional
			data, err = r.data(ctx, namespace, from.SecretRef.Name, &corev1.Secret{})
		}
		if err != nil {
			return nil, false, err
		}
		// Its names are unknown, so any of them may be a cache setting.
		missing = missing || data == nil && !isSet(optional)
		for key, value := range data {
			values[from.Prefix+key] = string(value)
		}
	}
	for _, v := range server.Env {
		from := v.ValueFrom
		if v.Value != "" || from == nil {
			// The kubelet's escape for a literal "$(" is "$$(".
			pairs := []string{"$$", "$"}
			for name, value := range values {
				pairs = append(pairs, "$("+name+")", value)
			}
			refers := false
			for name, gone := range lost {
				refers = refers || gone && strings.Contains(v.Value, "$("+name+")")
			}
			lost[v.Name] = refers
			values[v.Name] = strings.NewReplacer(pairs...).Replace(v.Value)
			continue
		}
		var data map[string][]byte
		var key string
		var optional *bool
		var err error
		switch {
		case from.SecretKeyRef != nil:
			key, optional = from.SecretKeyRef.Key, from.SecretKeyRef.Optional
			data, err = r.data(ctx, namespace, from.SecretKeyRef.Name, &corev1.Secret{})
		case from.ConfigMapKeyRef != nil:
			key, optional = from.ConfigMapKeyRef.Key, from.ConfigMapKeyRef.Optional
			data, err = r.data(ctx, namespace, from.ConfigMapKeyRef.Name, &corev1.ConfigMap{})
		default:
			// A field of the pod itself: the same source for every pod.
			values[v.Name], lost[v.Name] = fmt.Sprint(from.FieldRef, from.ResourceFieldRef), false
			continue
		}
		if err != nil {
			return nil, false, err
		}
		// The kubelet leaves an optional variable that is not there unset.
		if value, ok := data[key]; ok {
			values[v.Name], lost[v.Name] = string(value), false
		} else if !isSet(optional) {
			lost[v.Name] = true
		}
	}
	maps.DeleteFunc(values, func(name, _ string) bool { return !strings.HasPrefix(name, cacheVarPrefix) })
	for name, gone := range lost {
		missing = missing || gone && strings.HasPrefix(name, cacheVarPrefix)
	}
	return values, missing, nil
}

// volumeObject is a ConfigMap or Secret whose content a volume holds.
type volumeObject struct {
	kind     client.Object
	name     string
	optional *bool
	items    []corev1.KeyToPath
}

// missingFrom says whether the volume cannot be mounted with that content.
func (o volumeObject) missingFrom(data map[string][]byte) bool {
	if isSet(o.optional) {
		return false
	}
	return data == nil || slices.ContainsFunc(o.items, func(item corev1.KeyToPath) bool {
		_, ok := data[item.Key]
		return !ok
	})
}

func volumeObjects(v corev1.Volume) []volumeObject {
	var objects []volumeObject
	if c := v.ConfigMap; c != nil {
		objects = append(objects, volumeObject{&corev1.ConfigMap{}, c.Name, c.Optional, c.Items})
	}
	if s := v.Secret; s != nil {
		objects = append(objects, volumeObject{&corev1.Secret{}, s.SecretName, s.Optional, s.Items})
	}
	if v.Projected != nil {
		for _, source := range v.Projected.Sources {
			if c := source.ConfigMap; c != nil {
				objects = append(objects, volumeObject{&corev1.ConfigMap{}, c.Name, c.Optional, c.Items})
			}
			if s := source.Secret; s != nil {
				objects = append(objects, volumeObject{&corev1.Secret{}, s.Name, s.Optional, s.Items})
			}
		}
	}
	return objects
}

// withoutOptional returns v without the flags that allow a missing object: they
// say nothing about the file.
func withoutOptional(v corev1.Volume) corev1.Volume {
	v = *v.DeepCopy()
	if v.ConfigMap != nil {
		v.ConfigMap.Optional = nil
	}
	if v.Secret != nil {
		v.Secret.Optional = nil
	}
	return v
}

func isSet(b *bool) bool { return b != nil && *b }

// data returns the content of the Secret or ConfigMap, or nil if there is none
// of that name.
func (r *KeycloakReconciler) data(ctx context.Context, namespace, name string, obj client.Object) (map[string][]byte, error) {
	err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not read %s: %w", name, err)
	}
	data := map[string][]byte{}
	switch o := obj.(type) {
	case *corev1.Secret:
		maps.Copy(data, o.Data)
	case *corev1.ConfigMap:
		maps.Copy(data, o.BinaryData)
		for _, key := range slices.Sorted(maps.Keys(o.Data)) {
			data[key] = []byte(o.Data[key])
		}
	}
	return data, nil
}
