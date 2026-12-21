# Conductor architecture

Conductor is the pipeline orchestrator for the Idea Lab cluster. Conductor
receives webhook events from a GitHub App, provisions an isolated Kubernetes
namespace for each organization or account that installs the app, and runs
each tenant's pipeline as a Kubernetes Job in that tenant's namespace.

## Glossary

| Term | Meaning |
| --- | --- |
| Tenant | One GitHub App installation, which belongs to one organization or personal account |
| Tenant namespace | The Kubernetes namespace that holds every resource belonging to one tenant |
| Tenant bundle | The set of Kubernetes resources Conductor creates when a tenant installs the app and deletes when the tenant uninstalls it |
| Pipeline file | A Dockerfile or Docker Bake file in the tenant's repository that describes the build |
| Service container file | A YAML file in the tenant's repository that lists containers to run beside the build, such as a database for integration tests |
| Build Job | The Kubernetes Job that Conductor creates to run one pipeline |
| Backlog | The Conductor build pods across the whole cluster that Kubernetes has not yet placed on a node |

## System overview

```
            GitHub
              |
              | webhook (installation, push, ...)
              v
   +---------------------+        +-----------------------------+
   | Conductor replicas  |------->| Kubernetes API server       |
   | (2..n, stateless)   |        |                             |
   +---------------------+        |  idealab-conductor ns       |
              |                   |    Lease (backlog lock)     |
              | Checks API        |                             |
              | Contents API      |  tenant-<id> ns (per tenant)|
              v                   |    tenant bundle            |
            GitHub                |    build Jobs               |
                                  +-----------------------------+
```

Conductor keeps no state of its own. Every decision reads from the GitHub
event, the GitHub API, or the Kubernetes API, and Kubernetes (etcd) is the only
store for state about tenants and builds. Conductor does not use a separate
database or object store to record Kubernetes resources or their status.

## Replica count

Conductor runs as a Deployment with at least two replicas. Any replica can
receive any event, so two replicas can handle the same event, or events for the
same tenant, at the same time. Each operation is therefore either idempotent or
guarded by a Kubernetes Lease.

## Webhook receiver

The webhook receiver exists today in `main.go` and `internal/github`:

- `POST /github/events` accepts every event from every installation, because a
  GitHub App has one webhook URL
- `WebhookVerifier` rejects a request whose signature does not match the
  webhook secret, and rejects a body larger than 25 MiB
- `EventMonitor` parses the event and dispatches it by type
- Installation events go to the tenant provisioning handler
- Push events go to the build handler, for branch pushes and tag pushes alike.
  Conductor ignores a push that deletes a ref
- Before dispatching a build, Conductor exchanges the app's JWT for an
  installation token limited to the pushed repository

Conductor supports other event types by adding a case for that event type to
the dispatcher.

## Platform resources

Idea Lab provisions the following resources through the Conductor Helm
chart. Names below use the chart defaults. The Deployment runs as the
`conductor` ServiceAccount in `idealab-conductor`. The account disables
token automounting by default and the Deployment explicitly enables it on
the orchestrator Pods. Tenant build Pods use their namespace's `default`
ServiceAccount with token automounting disabled on the Pod.

| Resource | Purpose |
| --- | --- |
| `conductor-provisioner` ClusterRole and ClusterRoleBinding | Grant Conductor tenant provisioning permissions and cluster-wide Pod listing for the backlog count |
| `conductor-build-jobs` ClusterRole | Grants only Job creation. Conductor binds it separately in each tenant namespace at the end of provisioning |
| `conductor-backlog` Lease, Role and RoleBinding | Give all replicas one lock and permission to get and update only that Lease |
| `conductor-ingress` NetworkPolicy | Restricts inbound traffic to the external gateway |

The chart also provisions a binding for each admission policy. The bindings
activate the following checks and defaults.

| Policy | Applies to | Purpose |
| --- | --- | --- |
| `conductor-namespace` | Writes to Conductor infrastructure | Protect the orchestrator namespace and its resources |
| `conductor-provisioner` | Conductor's provisioning and Job requests | Check the tenant namespace name and label and restrict ConfigMap initialization |
| `conductor-build-defaults` | Tenant Job creation | Configure Pod DNS and fill in missing security settings and CPU and memory defaults before validation |
| `conductor-builds` | Tenant Job and Pod creation and updates | Enforce common container and host access restrictions |
| `conductor-build-secrets` | Tenant Job creation | Check references against Secret scope annotations |
| `conductor-build-configmaps` | Tenant Job creation | Check ConfigMap scopes and prohibit references to `conductor-config` |

Only `conductor-build-defaults` mutates requests. All five validating
policies use deny enforcement. The tenant bundle and individual build Jobs
remain Conductor's responsibility.

## Conductor namespace isolation

Idea Lab applies an ingress NetworkPolicy to every Pod in the Conductor
namespace. It allows TCP traffic to the named `http` port from Pods in
`idealab-gateway` labelled `gateway.networking.k8s.io/gateway-name: external`.
Both selectors must match the same source Pod. The chart shares
`gateway.namespace` and `gateway.external.name` with the HTTPRoute.
Egress remains unrestricted. Kubernetes NetworkPolicy permits
traffic from a Pod's own node, including kubelet health checks.

A separate ValidatingAdmissionPolicy protects the namespace against updates
and deletion and restricts writes to namespaced resources. Helmfile's
authenticated Kubernetes username must match `conductor.deploymentUser`.
The verified deployment identity is `system:admin`, the chart default.
Within this namespace, the only write granted to Conductor's ServiceAccount
is an update to the named backlog Lease.

The policy permits the Kubernetes controller manager and designated
controller ServiceAccounts to reconcile workloads and service endpoints,
maintain namespace defaults and perform cleanup. Nodes may delete Pods
where authorized. The policy covers Deployment and ReplicaSet scaling and
ephemeral container injection. Events and other subresources are outside
its scope. It does not filter reads or grant permissions.

## Tenant provisioning

The GitHub App installation ID identifies the tenant. Before changing
Kubernetes resources for either a `created` or a `deleted` installation
event, Conductor checks the current state of that installation through
GitHub's [Get an installation for the authenticated app](https://docs.github.com/en/rest/apps/apps#get-an-installation-for-the-authenticated-app)
endpoint. It authenticates with the app's JWT so the check works even after
the installation has been removed.

| Installation action | Installation exists (200) | Installation not found (404) |
| --- | --- | --- |
| `created` | Provision the tenant | Ignore the stale event |
| `deleted` | Ignore the stale event | Deprovision the tenant |

If Conductor cannot establish the installation state, it stops before
making any Kubernetes changes and reports the failure. Authentication
errors, rate limits, timeouts and GitHub service errors do not count as
confirmation that the installation was deleted.

### Idempotent provisioning

Once GitHub confirms the installation exists, Conductor runs the same
provisioning sequence on every creation delivery.
It uses `Create()` with deterministic names for all five resources.

1. Create `tenant-<installation ID>` with the tenant label. If it already
   exists, get the namespace by name. Stop if the label does not match or
   the namespace is terminating.
2. Create `conductor-config` with the initial tenant settings. On
   `AlreadyExists`, preserve the existing configuration.
3. Create the ResourceQuota using the initial aggregate limits from Idea Lab.
4. Create the NetworkPolicy using the platform's initial network rules.
5. Create the RoleBinding for `conductor-build-jobs`. This grants Job
   creation in a new namespace only after its isolation controls are in place.

After namespace verification, treat `AlreadyExists` as success for each
remaining resource. Stop on any other error. Concurrent or repeated
deliveries can complete a partial bundle without overwriting existing
settings. Conductor does not patch or replace existing objects.

The live ResourceQuota and NetworkPolicy are authoritative for the tenant's
aggregate limits and network access. Authorized administrators change those
resources directly. Changing Helm defaults affects only future creations.
The RoleBinding references a stable ClusterRole. Changes to that role's
permissions reach all bound tenants. Changing the immutable `roleRef`
requires a platform migration to replace existing bindings.

### Idempotent deprovisioning

Once GitHub confirms the installation is absent, Conductor requests deletion
of `tenant-<installation ID>`. An accepted deletion, a namespace already
terminating, or a namespace already absent all count as success. Conductor
reports other deletion failures. Kubernetes removes the namespace and its
contents asynchronously.

### Concurrent and out-of-order deliveries

Each handler checks GitHub again on redelivery. The check filters stale
events but cannot make a GitHub lookup and a Kubernetes operation atomic.
For example, an uninstall can occur after a creation handler checks GitHub
but before it creates the namespace. Cluster operators are responsible for
identifying and removing any stale tenants that remain. Conductor keeps no
event history, takes no tenant lifecycle lock and runs no background
reconciliation loop.

### Tenant bundle

The tenant bundle contains the following resources. The list is
non-exhaustive, and the bundle will gain resources as the design develops.

| Resource | Purpose |
| --- | --- |
| Namespace | `tenant-<installation ID>` with the label `conductor.idealab/tenant: "true"` selects the tenant admission policies |
| ConfigMap | `conductor-config` stores DNS nameservers, the Job deadline, per-build storage size and per-container resource defaults |
| ResourceQuota | Stores and enforces the aggregate compute, storage and object-count budget |
| NetworkPolicy | `build-isolation` selects every tenant Pod and defaults both ingress and egress to deny |
| RoleBinding | Grants Conductor the `conductor-build-jobs` role in this namespace |

### Tenant network isolation

The chart passes `conductor.tenant.networkPolicy` as JSON in
`TENANT_NETWORK_POLICY`. Conductor uses its `name` and `spec` to create one
`networking.k8s.io/v1` NetworkPolicy in the verified tenant namespace before
granting Job creation. The live policy owns the rules. They are not copied
into `conductor-config`. Changing the platform defaults does not update
existing tenant policies.

The policy selects every Pod with `podSelector: {}` and sets
`policyTypes: [Ingress, Egress]`. It has no ingress rules. Egress is denied
by default with one allow rule combining the following ports and the same
public IPv4 destination range:

| Direction | Destination | Allowed traffic |
| --- | --- | --- |
| Ingress | All tenant Pods | No new inbound connections |
| Egress | Public IPv4 | TCP 443, TCP 53 and UDP 53 |
| Egress | Other destinations and ports | None |

The rule starts with `0.0.0.0/0` and excludes private, shared, loopback,
link-local, documentation, benchmarking, multicast and reserved ranges.
The chart's exclusions cover Idea Lab's private Pod, Service and LAN
addresses. There is no IPv6 allow rule or cluster DNS exception. Builds
cannot connect directly to other build Pods, including those in the same
tenant. Containers in one Pod can still communicate over `localhost`.
Replies to allowed connections are permitted.

Kubernetes combines allowed traffic across all matching policies. Tenants
receive no permission to create or change NetworkPolicies. Platform
administrators must preserve the isolation rules when changing policies.
Node-local traffic is subject to the network implementation's exceptions.

The policy filters addresses, protocols and ports. It does not verify HTTPS
or DNS payloads, restrict public domains or prevent data exfiltration.
Publicly exposed Idea Lab endpoints remain reachable on allowed ports.
Tenants are responsible for code, dependencies and images they authorize
to handle build data and credentials.

### Per-tenant configuration

Each tenant's `conductor-config` sets Pod DNS resolvers, the deadline and
storage size for each build, and default CPU and memory settings per container.

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: conductor-config
data:
  activeDeadlineSeconds: "900"
  dnsNameservers: "1.1.1.1,8.8.8.8"
  buildStorageSize: "10Gi"
  defaultCPURequest: "100m"
  defaultMemoryRequest: "128Mi"
  defaultCPULimit: "500m"
  defaultMemoryLimit: "512Mi"
```

The default allowance is 15 minutes per Job. A platform administrator can
raise the allowance for a tenant by updating this value. Conductor reads the
ConfigMap before constructing each Job and copies the positive integer into
`spec.activeDeadlineSeconds`. Missing or invalid settings fail the build
before submission. Changes apply to future Jobs only.

### Build Pod DNS

The chart joins `conductor.tenant.dnsNameservers` into the comma-separated
string `TENANT_DNS_NAMESERVERS`. Conductor seeds `dnsNameservers` only
when creating the tenant ConfigMap. Tenant administration can change this
field to select one to three public IPv4 resolvers, with no spaces between
entries. Existing tenant ConfigMaps need this key before Job admission.

On Job creation, `conductor-build-defaults` sets `dnsPolicy: None` and
splits the stored string into `spec.template.spec.dnsConfig.nameservers`.
This replaces the cluster DNS defaults for all containers in the Pod.
Changing nameservers affects future Jobs without changing the NetworkPolicy.
The setting selects the default resolvers. Workloads can contact other
public resolvers on the allowed ports. Naming a private resolver does not
authorize access to it.

### Aggregate tenant budget

The chart passes `conductor.tenant.resourceQuota` as JSON in
`TENANT_RESOURCE_QUOTA`. Conductor uses that map directly to initialize
the tenant's ResourceQuota. Its `spec.hard` field is the sole source of
the tenant's aggregate limits after provisioning.

```yaml
spec:
  hard:
    requests.cpu: "1"
    limits.cpu: "2"
    requests.memory: 2Gi
    limits.memory: 2Gi
    pods: "5"
    count/jobs.batch: "7"
    persistentvolumeclaims: "5"
    requests.storage: 50Gi
    secrets: "15"
    configmaps: "15"
```

The limits apply across the namespace. Five non-terminal Pods is a ceiling,
not a guarantee of five simultaneous builds. CPU or memory limits can bind
first. Completed Jobs and their claims count toward the seven-Job and
five-PVC limits until the respective objects are deleted. The 15-ConfigMap
limit includes `conductor-config` and Kubernetes-managed ConfigMaps. The
separate cap of 15 Secrets bounds the combined scope checks to at most 30
parameter evaluations per Job creation.

At 10 GiB per claim, five claims use the full 50 GiB tenant storage budget.
Ten such tenants can request up to 500 GiB in total. Quotas do not reserve
that capacity in advance.

Kubernetes enforces changes to the live ResourceQuota at admission.
Conductor does not watch ConfigMaps or synchronize quotas.

### Container resource defaults

The Idea Lab chart passes `conductor.tenant.resourceDefaults` to Conductor
as a JSON object in `TENANT_RESOURCE_DEFAULTS`. During initial provisioning,
Conductor copies its four string values into `conductor-config` alongside
the deadline. Changing Helm values affects new tenants only. Platform
administrators can change an existing tenant's defaults in that tenant's
ConfigMap. Existing ConfigMaps need all four keys before builds use them.

The `conductor-build-defaults` MutatingAdmissionPolicy uses the Job
namespace's `conductor-config` as its ConfigMap parameter. Its binding sets
`parameterNotFoundAction: Deny` so a missing configuration blocks Job
creation. Kubernetes reads the parameter during admission. The build
containers receive no reference to the configuration itself.

For each regular and init container, including the builder, BuildKit and
tenant services, admission treats CPU and memory independently:

- If both fields are absent, apply the configured request and limit.
- If only a request is present, use the larger of that request and the
  default limit as the limit.
- If only a limit is present, use the smaller of that limit and the
  default request as the request.
- Preserve values already present at admission and all unrelated resources.

For example, a container requesting two CPUs with no CPU limit gets a
two-CPU limit when the configured default limit is `500m`. Each default
request must be no larger than its corresponding default limit.

The ResourceQuota enforces the tenant's aggregate budget at Pod admission.
The bundle contains no LimitRange or additional per-container thresholds.

## Tenant secrets and variables

Tenants need secrets, such as API tokens, registry credentials and
certificates, inside their builds. GitHub does not let any app read the values
of GitHub Actions secrets, so Conductor cannot copy them from GitHub.

A separate tenant administration service stores tenant secrets and variables in
the tenant namespace. That service is designed in its own document, and this
design assumes it exists. The service provides the following to Conductor:

- Secrets are Kubernetes Secrets in the tenant namespace, and variables are
  ConfigMaps in the tenant namespace
- Each secret and variable carries a scope: the whole tenant, or a list of
  repositories, matching how GitHub Actions scopes secrets to an organization or
  a repository
- Secret values are write-only for tenants, as in GitHub Actions

### Declaring build inputs

A reference names a whole Secret or ConfigMap with `envFrom`, or selects a
key with `env[].valueFrom.secretKeyRef` or `configMapKeyRef`. For example,
a service can map the `DATABASE_PASSWORD` key to `POSTGRES_PASSWORD`.
The kubelet resolves values. Conductor does not list or read tenant inputs.

The builder can import a named Secret and ConfigMap with `envFrom`. A Bake
target declares which environment variables to offer as BuildKit secrets.
The builder runs a fixed `docker buildx bake` command without constructing
per-key flags. A Dockerfile consumes a declared secret with
`RUN --mount=type=secret,id=API_TOKEN`. A standalone Dockerfile cannot
request arbitrary builder environment variables through that mount alone.

### Repository authorization

Conductor sets the Job annotation `conductor.idealab/repository-id` from the numeric
GitHub repository ID in the verified push. The platform controls the scope
annotation on each input. For example, `conductor.idealab/scope: "tenant"`
permits the whole tenant and `conductor.idealab/scope: "123,456"` permits
those two repository IDs.
Every key in an object shares its scope. The platform configuration
`conductor-config` is never a build input.

The Idea Lab chart installs two ValidatingAdmissionPolicies for Job creation
only, one parameterized by Secrets and one by ConfigMaps. Each binding uses
`selector: {}` with no parameter namespace, so Kubernetes selects all objects
of that kind in the Job namespace. Each evaluation allows unrelated objects.
For a referenced object, it requires tenant scope or an exact repository ID
match. Missing or malformed scope denies access. The policies examine both regular and
init containers, direct and projected input volumes, and image pull Secrets.

Every matching parameter must pass. The namespace quotas bound the number
of evaluations per Job by the sum of the two object limits, including
platform objects. These two policies do not run again on Pod creation.
The separate build security policy still checks both Jobs and Pods.

Both bindings use `parameterNotFoundAction: Allow`. An empty parameter set
does not block a build. Admission checks existing objects only. A missing
reference can resolve later without another scope check. The design trusts
the administrators who create and rescope inputs during the Job lifetime.

## Build flow

Conductor runs the following steps for each push event.

```
push event
   |
   v
fetch pipeline file and service container file      (GitHub Contents API)
   |
   v
parse service container file into containers
   |
   v
read conductor-config and prepare the Job
   |
   v
acquire backlog Lease  -- timeout -->  report failed check, stop
   |
   v
count backlog  -- at or above threshold -->  release Lease, report failed check, stop
   |
   v
create build Job in tenant namespace
   |
   v
release backlog Lease
```

### Fetching the files

Conductor fetches the pipeline file and the service container file from the
tenant's repository at the pushed commit SHA. Conductor uses the GitHub REST
Contents API, one request per file, with the installation token limited to the
pushed repository. Conductor does not use Git, so the Conductor image contains
no Git client.

The GitHub API rate limit applies per installation, at a baseline of 5,000
requests per hour, so these two requests count against the tenant's own limit.

### Parsing the service container file

The service container file is a YAML list of Kubernetes container definitions,
with the same fields as an entry under `containers` in a pod spec:

```yaml
- name: postgres
  image: postgres:16
  env:
    - name: POSTGRES_PASSWORD
      value: test
  ports:
    - containerPort: 5432
  readinessProbe:
    exec:
      command: ["pg_isready", "-U", "postgres"]
    periodSeconds: 2

- name: redis
  image: redis:7
  ports:
    - containerPort: 6379
```

Conductor decodes the file into Go values of type `[]corev1.Container` and
never treats the file as a Kubernetes manifest:

1. Conductor splits the file into YAML documents with the YAML reader in
   `k8s.io/apimachinery/pkg/util/yaml`
2. Conductor rejects the file when it holds more than one document. A
   malicious file can append `---` followed by other Kubernetes resources, and
   rejection stops that file from producing a build. This behavior may change
   in the future
3. Conductor decodes the single document with `sigs.k8s.io/yaml`'s
   `UnmarshalStrict`, which returns an error for any field a container does not
   have
4. Conductor sets `restartPolicy: Always` on each container, which makes it a
   native sidecar

The decoded value can only hold container fields, and the build Job is the only
object Conductor submits, so the file cannot create any other Kubernetes
resource. Conductor does not sanitize the container definitions. The admission
policy described under [Build pod security](#build-pod-security) rejects any
container that breaks the security rules.

### Backlog limit

Kubernetes does not check cluster capacity when it creates a Job or a pod. A pod
that fits on no node waits unscheduled, and Kubernetes has no cluster-wide limit
on how many pods can wait. Conductor enforces a cluster-wide limit on its own
waiting pods, set by a configurable threshold such as 15.

The backlog is the number of pods carrying the Conductor build label, in any
namespace, that Kubernetes has not placed on a node. Such a pod has an empty
`spec.nodeName`. A pod that has been placed on a node already holds its
resources, so Conductor does not count it, even while its images download. The
label selector keeps unscheduled pods that do not belong to Conductor out of
the count.

Several replicas can check the backlog at the same moment. Without a lock, 15
replicas could each read a backlog of 14, and each create a Job, leaving 29
waiting pods against a limit of 15. Conductor prevents that with a Kubernetes
Lease in the Conductor namespace.

The Idea Lab Conductor chart provisions this Lease alongside its Role and
RoleBinding. The Helm value `conductor.backlog.leaseName` defaults to
`conductor-backlog` and supplies the Lease name, the Role's `resourceNames`
restriction and the Deployment's `BACKLOG_LEASE_NAME` environment variable.
The chart creates the Lease with an empty spec. Conductor manages the
holder, duration and timestamps at runtime. Releasing the lock updates
the Lease in place. Only Idea Lab owns its creation and deletion.

All replicas share this Lease. Conductor can only get and update it. If
the Lease is missing, Conductor fails admission and reports a failed check
until Idea Lab restores the Lease.

For each build:

1. The replica acquires the Lease. While another replica holds the Lease, the
   replica waits, up to a configurable timeout
2. When the timeout expires first, the replica reports a failed check that
   states the Lease could not be acquired, and stops
3. The replica counts the backlog
4. When the backlog is at or above the threshold, the replica releases the
   Lease, reports a failed check that states the cluster backlog is full, and
   stops
5. The replica submits the build Job with `Create()`
6. The replica releases the Lease after the Job exists

## Build Job

Conductor derives a deterministic Job name from the GitHub delivery ID.
If `Create()` returns `AlreadyExists`, Conductor treats the delivery as
already submitted and leaves the Job unchanged. After TTL cleanup, the name
is available again and redelivery can start another build.

Each build Job runs one pod with these containers:

```
build pod (tenant namespace, Conductor build label)
|
+-- init containers (native sidecars, restartPolicy: Always)
|     +-- buildkitd          rootless BuildKit daemon, injected by Conductor
|     +-- <tenant services>  from the service container file, such as postgres
|
+-- containers
      +-- builder            runs buildx bake or buildx build against
                             the buildkitd sidecar
```

- Sidecars start before the builder and keep running while it runs. When the
  builder exits, Kubernetes stops the sidecars and the pod completes
- Every container in the pod shares one network, so the builder and buildkitd
  reach the service containers on `localhost`
- The builder runs `buildx bake` or `buildx build` with the buildkitd sidecar as
  its remote builder, and sends the pipeline file to it
- The tenant's Dockerfile fetches the tenant's source itself, for example by
  using a base image that contains Git. Conductor passes a short-lived,
  read-only installation token limited to the pushed repository into the build
  as a BuildKit secret mount
- The builder requests the `network.host` entitlement so Dockerfile steps
  using `RUN --network=host` can reach service containers on `localhost`
- Conductor omits `serviceAccountName` and sets
  `spec.template.spec.automountServiceAccountToken: false` on every Job.
  Kubernetes assigns the tenant namespace's `default` ServiceAccount
- The pod's `restartPolicy` is `Never`

### BuildKit sidecar

Conductor injects one rootless BuildKit daemon per Job as a native sidecar.
Conductor sets the following fields when constructing the Job. The chart
applies the same admission rules to this sidecar as to other containers.

```yaml
name: buildkitd
image: moby/buildkit:rootless
imagePullPolicy: Always
restartPolicy: Always
args:
  - --allow-insecure-entitlement
  - network.host
```

The kubelet resolves the moving `rootless` tag at each container start.
This picks up security patches and other upstream changes without updating
a digest in the chart. Running containers keep their current image.

The daemon uses the image entrypoint. Its only explicit entitlement is
`network.host`, which does not enable Kubernetes `hostNetwork`. BuildKit
keeps its default process sandbox for Dockerfile `RUN` steps. Conductor
omits `--oci-worker-no-process-sandbox` and leaves the Pod's user namespace
and `/proc` mount settings at their defaults.

### Build storage

The chart supplies `conductor.tenant.buildStorageSize` through
`TENANT_BUILD_STORAGE_SIZE` to initialize the tenant ConfigMap.
Conductor reads `buildStorageSize` from the tenant configuration for each
new Job. It declares one generic ephemeral volume in the Pod template.
The chart passes `conductor.buildStorage.volumeName` and
`conductor.buildStorage.storageClassName` through `BUILD_STORAGE_VOLUME_NAME`
and `BUILD_STORAGE_CLASS_NAME`. The default volume definition is:

```yaml
volumes:
  - name: build-storage
    ephemeral:
      volumeClaimTemplate:
        spec:
          storageClassName: standard
          accessModes: [ReadWriteOnce]
          resources:
            requests:
              storage: 10Gi
```

Kubernetes creates a PVC owned by the Pod. The existing Longhorn
`standard` StorageClass provisions one copy of the data. Conductor needs
no PVC permissions. The claim size comes from the Job template, while
`requests.storage` limits the sum of requested PVC sizes in the namespace.

All containers share this capacity. Conductor mounts the `buildkitd`
subdirectory at `/home/user/.local/share/buildkit` in the daemon and the
`builder` subdirectory at `/workspace` in the builder. Tenant services
declare their own mounts in the service container file, for example:

```yaml
- name: redis
  image: redis:7
  volumeMounts:
    - name: build-storage
      mountPath: /data
      subPath: redis
```

Omitting `subPath` exposes the volume root. Conductor leaves tenant mounts
unchanged. Tenants choose which directories to share and are responsible
for avoiding collisions and ensuring their images can use the mounted
paths as non-root users. Subdirectories have no separate capacity limits.
Containers must mount writable paths for application data and temporary
files. Node-local runtime logs and image storage remain outside the PVC.

### Deadline and cleanup

Kubernetes enforces the Job deadline from its start time. Scheduling delays,
image pulls, missing inputs, initialization, execution and retries all consume
the same wall-clock allowance. On expiry Kubernetes terminates the Pods and
fails the Job with `DeadlineExceeded`. Conductor does not monitor Pods for
timeouts.

Each build Job sets `ttlSecondsAfterFinished`. Kubernetes deletes the Job
and its Pod when the TTL expires after completion or failure. Pod deletion
triggers garbage collection of its PVC. The StorageClass's `Delete` reclaim
policy removes the backing volume. Tenant secrets and variables belong to
the tenant administration service and outlive any single build.

## Build pod security

The BuildKit daemon follows the same container security rules as the builder
and tenant services. It receives no exception for seccomp, AppArmor,
capabilities or privilege escalation.

The Idea Lab Conductor chart installs a MutatingAdmissionPolicy and its
binding using `admissionregistration.k8s.io/v1` (Kubernetes 1.36 or later).
The binding selects namespaces labelled `conductor.idealab/tenant: "true"`. On Job
creation, Kubernetes fills in missing security settings in the Job's pod
template before validation. The policy covers both `containers` and
`initContainers`, including tenant services. It does not run on Pod creation
or Job updates.

Tenants can omit `securityContext` entirely. The chart's
`conductor.buildSecurityDefaults` supplies these defaults:

```yaml
readOnlyRootFilesystem: true
runAsNonRoot: true
allowPrivilegeEscalation: false
capabilities:
  drop: ["ALL"]
seccompProfile:
  type: RuntimeDefault
```

Kubernetes preserves explicit fields, including those inside a partially
specified security context. For example, a service that sets only
`runAsUser: 1000` keeps that UID and receives the remaining defaults.
An explicit request for privilege escalation survives mutation and fails
validation. The image must support running as a non-root user.

The separate ValidatingAdmissionPolicy checks the resulting Job template
and the Pods created from it. Its requirements apply independently of the
chart's configurable defaults:

- Every container in the pod, in both `initContainers` and `containers`,
  must use a read-only root filesystem, run as non-root, disallow privilege
  escalation, drop all capabilities, and use the `RuntimeDefault` seccomp
  profile. Tenant service containers are init containers, and a
  ValidatingAdmissionPolicy checks only the fields its expressions read, so the
  policy's expressions read both lists

Conductor injects the `buildkitd` container into every build pod. Kubernetes
rejects a pod in which two containers share a name, so a tenant container with
the name `buildkitd` makes Kubernetes reject the pod. A tenant container that
runs BuildKit under any other name must meet the `restricted` profile.

Kubernetes RBAC checks only that Conductor's service account may create Jobs in
the tenant namespace. RBAC does not inspect the pod that a Job describes, so any
account that can create Jobs can submit a privileged container. The admission
policy is therefore the control that rejects a tenant container asking for
privileged mode, added capabilities, root, or host access, whichever account
creates the Job.

Conductor copies the decoded tenant containers into the build Job unchanged and
does not filter their fields. The service container file decodes only into
containers. Tenant services cannot select a ServiceAccount or override
`automountServiceAccountToken`, volumes, host networking or the Pod security
context.

The policy checks Jobs as well as pods. The Job controller creates a build pod
only after the Job exists, so a policy that checked only pods would reject the
pod after Kubernetes had accepted the Job, leaving a Job
with no pod and no failed check. Checking the pod template inside each Job makes
the create request fail, and Conductor reports the failed check. The policy
matches both resources and reads the pod spec from whichever object arrives:

```yaml
matchConstraints:
  resourceRules:
    - apiGroups: [""]
      apiVersions: ["v1"]
      resources: ["pods"]
      operations: ["CREATE", "UPDATE"]
    - apiGroups: ["batch"]
      apiVersions: ["v1"]
      resources: ["jobs"]
      operations: ["CREATE", "UPDATE"]
variables:
  - name: podSpec
    expression: "object.kind == 'Job' ? object.spec.template.spec : object.spec"
```

The rule for pods covers pods that something other than a Job creates.

The ValidatingAdmissionPolicy and its ValidatingAdmissionPolicyBinding are
cluster-scoped. The Conductor Helm chart in the Idea Lab repository installs
them, through Helmfile, at the same time as Conductor. The binding selects
namespaces by the tenant label, so the tenant bundle applies the policy to a
tenant by labelling the tenant namespace.

Build pods do not run a container runtime such as dockerd, and the cluster does
not use a sandboxed runtime such as gVisor or Kata. Tenants who need a
database or other service during a build declare it in the service container
file.

## Status reporting

Conductor reports a failure to the GitHub Checks API when the failure happens
before the build Job exists. Conductor has the installation ID, the repository
and the commit SHA from the event, so Conductor creates a failed check run on
the pushed commit that states why the build did not start. Reporting is
idempotent, so repeated deliveries of one event produce one failed check run.

Failures that Conductor reports:

- Fetching the pipeline file or the service container file failed
- The tenant Job settings are missing, unreadable or invalid
- The service container file holds more than one YAML document or does not
  decode
- The backlog Lease could not be acquired before the timeout
- The cluster backlog is at or above the threshold
- Kubernetes rejected the build Job

After the build Job exists, the build Job reports the build's status.

## Service accounts

Conductor is one process that receives GitHub events, parses them, and
dispatches them to tenant provisioning or to the build flow. Conductor runs as
one service account. Conductor never executes tenant code.

Kubernetes creates a `default` ServiceAccount in every tenant namespace.
Conductor neither provisions nor modifies it and grants it no roles.
Conductor disables token automounting on the Job's Pod template so no
container in the build Pod receives an automatically mounted API token.

```
conductor ServiceAccount (idealab-conductor ns)
  |
  +-- Role (idealab-conductor ns)
  |     leases: get, update (resourceNames: conductor-backlog)
  |
  +-- ClusterRole (cluster-wide)
  |     pods: list (backlog count only)
  |     namespaces: get, create, delete
  |     configmaps: create (admission restricts this to conductor-config)
  |     configmaps: get (resourceNames: conductor-config)
  |     resourcequotas, networkpolicies, rolebindings: create
  |     clusterroles: bind  (resourceNames: conductor-build-jobs)
  |
  +-- RoleBinding in each tenant ns --> ClusterRole conductor-build-jobs
        jobs: create

default ServiceAccount (tenant-<id> ns, Kubernetes-managed)
  |
  +-- no tenant roles, automountServiceAccountToken: false on the build Pod
```

- Conductor can create Jobs only in namespaces that hold the tenant bundle's
  RoleBinding, so it cannot create Jobs anywhere else
- Conductor cannot patch or delete individual Jobs. Kubernetes handles cleanup
- The provisioner can get any namespace by name and read a ConfigMap named
  `conductor-config` in any namespace, including non-tenant namespaces.
  Admission does not filter reads. Conductor verifies the tenant namespace
  before reading its configuration during provisioning
- Conductor can initialize the tenant configuration once. It cannot update
  it or list namespaces, Secrets or ConfigMaps
- The `bind` permission lets Conductor create the tenant RoleBinding for
  `conductor-build-jobs` during provisioning without holding cluster-wide
  permission to create Jobs

## Open questions

- File names and repository paths for the pipeline file and the service
  container file
- How the pipeline file's contents reach the builder container in the build pod
- How the build Job reports the build's status to the GitHub Checks API after
  it starts
