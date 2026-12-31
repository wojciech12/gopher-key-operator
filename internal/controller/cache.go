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
func (r *KeycloakReconciler) cacheHash(ctx context.Context, namespace string, pod *corev1.PodSpec) (string, error) {
	server := &pod.Containers[0]
	variables, err := r.cacheVariables(ctx, namespace, server)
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
		// Whether a missing object is allowed says nothing about the file.
		v = *v.DeepCopy()
		if v.ConfigMap != nil {
			v.ConfigMap.Optional = nil
		}
		if v.Secret != nil {
			v.Secret.Optional = nil
		}
		sources = append(sources, mount, v)
		configMaps, secrets := volumeObjects(v)
		for _, name := range configMaps {
			data, err := r.data(ctx, namespace, name, &corev1.ConfigMap{})
			if err != nil {
				return "", err
			}
			sources = append(sources, data)
		}
		for _, name := range secrets {
			data, err := r.data(ctx, namespace, name, &corev1.Secret{})
			if err != nil {
				return "", err
			}
			sources = append(sources, data)
		}
	}

	// JSON writes map keys in order.
	b, err := json.Marshal([]any{variables, sources})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// cacheVariables returns the values of the container's KC_CACHE variables. As
// for the kubelet, env wins over envFrom, and a later envFrom over an earlier.
func (r *KeycloakReconciler) cacheVariables(ctx context.Context, namespace string, server *corev1.Container) (map[string]string, error) {
	variables := map[string]string{}
	for _, from := range server.EnvFrom {
		var data map[string][]byte
		var err error
		switch {
		case from.ConfigMapRef != nil:
			data, err = r.data(ctx, namespace, from.ConfigMapRef.Name, &corev1.ConfigMap{})
		case from.SecretRef != nil:
			data, err = r.data(ctx, namespace, from.SecretRef.Name, &corev1.Secret{})
		}
		if err != nil {
			return nil, err
		}
		for key, value := range data {
			if name := from.Prefix + key; strings.HasPrefix(name, cacheVarPrefix) {
				variables[name] = string(value)
			}
		}
	}
	// The kubelet puts earlier variables into $(NAME).
	var earlier []string
	for _, v := range server.Env {
		if v.ValueFrom == nil {
			earlier = append(earlier, "$("+v.Name+")", v.Value)
		}
		if !strings.HasPrefix(v.Name, cacheVarPrefix) {
			continue
		}
		value := strings.NewReplacer(earlier...).Replace(v.Value)
		if from := v.ValueFrom; from != nil {
			var data map[string][]byte
			var key string
			var err error
			switch {
			case from.SecretKeyRef != nil:
				key = from.SecretKeyRef.Key
				data, err = r.data(ctx, namespace, from.SecretKeyRef.Name, &corev1.Secret{})
			case from.ConfigMapKeyRef != nil:
				key = from.ConfigMapKeyRef.Key
				data, err = r.data(ctx, namespace, from.ConfigMapKeyRef.Name, &corev1.ConfigMap{})
			default:
				// A field of the pod itself: the same source for every pod.
				value = fmt.Sprint(from.FieldRef, from.ResourceFieldRef)
			}
			if err != nil {
				return nil, err
			}
			if key != "" {
				value = string(data[key])
			}
		}
		variables[v.Name] = value
	}
	return variables, nil
}

// volumeObjects names the ConfigMaps and Secrets whose content the volume holds.
func volumeObjects(v corev1.Volume) (configMaps, secrets []string) {
	if v.ConfigMap != nil {
		configMaps = append(configMaps, v.ConfigMap.Name)
	}
	if v.Secret != nil {
		secrets = append(secrets, v.Secret.SecretName)
	}
	if v.Projected != nil {
		for _, s := range v.Projected.Sources {
			if s.ConfigMap != nil {
				configMaps = append(configMaps, s.ConfigMap.Name)
			}
			if s.Secret != nil {
				secrets = append(secrets, s.Secret.Name)
			}
		}
	}
	return configMaps, secrets
}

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
