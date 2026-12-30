package org.keycloak.operator.controllers;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Base64;
import java.util.List;
import java.util.Map;
import java.util.Optional;

import org.keycloak.operator.Config;
import org.keycloak.operator.ContextUtils;
import org.keycloak.operator.crds.v2beta1.deployment.Keycloak;
import org.keycloak.operator.crds.v2beta1.deployment.spec.NetworkPolicySpec;

import io.fabric8.kubernetes.api.model.Quantity;
import io.fabric8.kubernetes.api.model.Secret;
import io.fabric8.kubernetes.api.model.SecretBuilder;
import io.fabric8.kubernetes.api.model.SecretList;
import io.fabric8.kubernetes.api.model.apps.StatefulSet;
import io.fabric8.kubernetes.client.KubernetesClient;
import io.fabric8.kubernetes.client.dsl.MixedOperation;
import io.fabric8.kubernetes.client.dsl.NonNamespaceOperation;
import io.fabric8.kubernetes.client.dsl.Resource;
import io.fabric8.kubernetes.client.utils.Serialization;
import io.javaoperatorsdk.operator.api.reconciler.Context;
import io.javaoperatorsdk.operator.api.reconciler.dependent.managed.ManagedWorkflowAndDependentResourceContext;
import org.mockito.Mockito;

/**
 * Writes what the official operator would create for each input. It calls the
 * operator's own builders; only the cluster around them is a mock. It lives in
 * their package because some of them are protected.
 *
 * Arguments: the inputs directory, the outputs directory.
 */
public class Record {

    /** The values of the official application.properties, with the release image. */
    static final Config CONFIG = () -> new Config.Keycloak() {
        public String image() { return "quay.io/keycloak/keycloak:26.8.4"; }
        public String imagePullPolicy() { return "Always"; }
        public boolean startOptimized() { return false; }
        public int pollIntervalSeconds() { return 60; }
        public long updatePodDeadlineSeconds() { return 300; }
        public Map<String, String> podLabels() { return Map.of(); }
        public Config.ResourceRequirements resources() {
            return new Config.ResourceRequirements() {
                public Resources requests() { return () -> new Quantity("1700", "Mi"); }
                public Resources limits() { return () -> new Quantity("2", "Gi"); }
            };
        }
    };

    /** The one Secret that inputs may take options from. */
    static final Secret PROBE_OPTIONS = new SecretBuilder()
            .addToData("relative-path", base64("/from-secret"))
            .addToData("scheme", base64("http"))
            .build();

    static String base64(String value) {
        return Base64.getEncoder().encodeToString(value.getBytes(StandardCharsets.UTF_8));
    }

    @SuppressWarnings("unchecked")
    public static void main(String[] args) throws Exception {
        List<Path> inputs;
        try (var files = Files.list(Path.of(args[0]))) {
            inputs = files.sorted().toList();
        }
        for (Path input : inputs) {
            Keycloak kc = Serialization.unmarshal(Files.readString(input), Keycloak.class);
            // KeycloakController.reconcile writes this default to the object before it builds anything.
            if (kc.getSpec().getInstances() == null) {
                kc.getSpec().setInstances(1);
            }

            Context<Keycloak> context = Mockito.mock(Context.class, Mockito.RETURNS_DEEP_STUBS);
            KubernetesClient client = Mockito.mock(KubernetesClient.class, Mockito.RETURNS_DEEP_STUBS);
            Mockito.when(context.getClient()).thenReturn(client);
            MixedOperation<Secret, SecretList, Resource<Secret>> secrets = Mockito.mock(MixedOperation.class);
            NonNamespaceOperation<Secret, SecretList, Resource<Secret>> inNamespace = Mockito.mock(NonNamespaceOperation.class);
            Resource<Secret> probeOptions = Mockito.mock(Resource.class);
            Mockito.when(client.secrets()).thenReturn(secrets);
            Mockito.when(secrets.inNamespace(kc.getMetadata().getNamespace())).thenReturn(inNamespace);
            Mockito.when(inNamespace.withName("probe-options")).thenReturn(probeOptions);
            Mockito.when(probeOptions.get()).thenReturn(PROBE_OPTIONS);
            ManagedWorkflowAndDependentResourceContext workflow = Mockito.mock(ManagedWorkflowAndDependentResourceContext.class);
            Mockito.when(context.managedWorkflowAndDependentResourceContext()).thenReturn(workflow);
            Mockito.when(workflow.get(ContextUtils.OLD_DEPLOYMENT_KEY, StatefulSet.class)).thenReturn(Optional.empty());
            Mockito.when(workflow.getMandatory(ContextUtils.OPERATOR_CONFIG_KEY, Config.class)).thenReturn(CONFIG);
            Mockito.when(workflow.getMandatory(ContextUtils.WATCHED_RESOURCES_KEY, WatchedResources.class))
                    .thenReturn(Mockito.mock(WatchedResources.class));
            Mockito.when(workflow.getMandatory(ContextUtils.DIST_CONFIGURATOR_KEY, KeycloakDistConfigurator.class))
                    .thenReturn(new KeycloakDistConfigurator());

            List<Object> objects = new ArrayList<>();
            objects.add(new KeycloakDeploymentDependentResource().initialDesired(kc, context));
            objects.add(new KeycloakServiceDependentResource().desired(kc, context));
            objects.add(new KeycloakDiscoveryServiceDependentResource().desired(kc, context));
            if (KeycloakIngressDependentResource.isIngressEnabled(kc)) {
                objects.add(new KeycloakIngressDependentResource().desired(kc, context));
            }
            if (NetworkPolicySpec.isNetworkPolicyEnabled(kc)) {
                objects.add(new KeycloakNetworkPolicyDependentResource().desired(kc, context));
            }

            StringBuilder out = new StringBuilder();
            for (Object object : objects) {
                String yaml = Serialization.asYaml(object);
                out.append(yaml.startsWith("---") ? "" : "---\n").append(yaml);
            }
            Files.writeString(Path.of(args[1]).resolve(input.getFileName()), out.toString());
        }
    }
}
