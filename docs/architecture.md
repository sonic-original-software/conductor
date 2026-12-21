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
   | (0..n, stateless)   |        |                             |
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

Conductor runs as a Deployment with any number of replicas, from 0 to 100 or
more. Every part of this design works at every replica count. Any replica can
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

## Tenant provisioning

Conductor provisions a tenant when it receives an `installation` event with the
`created` action, and deprovisions the tenant when it receives the `deleted`
action. The installation ID identifies the tenant.

Provisioning and deprovisioning are idempotent. GitHub retries failed
deliveries, and a person can redeliver an event by hand, so Conductor can
receive the same installation event more than once and on more than one
replica. Creating a resource that already exists counts as success, and
deleting a resource that is already gone counts as success.

Deprovisioning deletes the tenant namespace, and Kubernetes deletes every
resource inside the namespace with it.

### Tenant bundle

The tenant bundle contains the following resources. The list is
non-exhaustive, and the bundle will gain resources as the design develops.

| Resource | Purpose |
| --- | --- |
| Namespace | Holds every tenant resource, and carries the label that applies the build admission policy |
| ResourceQuota | Limits the CPU, memory and object counts the tenant can use |
| NetworkPolicy | Blocks traffic from the tenant's pods to other tenants' pods and to cluster services |
| ServiceAccount | Identity for the tenant's build pods, with `automountServiceAccountToken: false` so tenant code receives no Kubernetes API token |
| RoleBinding | Grants Conductor's service account permission to create build Jobs in this namespace |

Tenant workloads have no Kubernetes RBAC permissions, no access to
cluster-scoped resources, and no network route to other tenants or to cluster
services.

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

Conductor selects the Secrets and ConfigMaps whose scope matches the pushed
repository and adds them to the build Job. Conductor reads only their metadata,
never secret values, as described under [Service accounts](#service-accounts). The build passes secrets to BuildKit
as secret mounts, which keeps secret values out of image layers.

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
acquire backlog Lease  -- timeout -->  report failed check, stop
   |
   v
count backlog  -- at or above threshold -->  release Lease, report failed check, stop
   |
   v
server-side apply build Job in tenant namespace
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
Lease in the Conductor namespace:

1. The replica acquires the Lease. While another replica holds the Lease, the
   replica waits, up to a configurable timeout
2. When the timeout expires first, the replica reports a failed check that
   states the Lease could not be acquired, and stops
3. The replica counts the backlog
4. When the backlog is at or above the threshold, the replica releases the
   Lease, reports a failed check that states the cluster backlog is full, and
   stops
5. The replica creates the build Job with server-side apply
6. The replica releases the Lease after the Job exists

## Build Job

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
- Dockerfile `RUN` steps execute in a network namespace of BuildKit's own. A
  `RUN --network=host` step uses the pod's network and reaches the service
  containers on `localhost`. Conductor starts buildkitd with
  `--allow-insecure-entitlement network.host`, and the builder requests the
  `network.host` entitlement for each build
- The pod runs as the tenant's ServiceAccount, with no API token mounted
- The pod's `restartPolicy` is `Never`

### Cleanup

No event leaves a Kubernetes resource behind. Each build Job sets
`ttlSecondsAfterFinished`, and Kubernetes deletes the Job and its pod after the
Job finishes. Build pods mount no persistent volumes. Tenant secrets and
variables belong to the tenant administration service and outlive any single
build.

## Build pod security

The buildkitd sidecar needs a relaxed seccomp profile and AppArmor profile to
run rootless, which the Kubernetes Pod Security `restricted` and `baseline`
profiles both forbid. Every tenant container must meet the `restricted`
profile. A namespace-wide Pod Security label cannot express both rules, so
Conductor enforces them with a ValidatingAdmissionPolicy:

- The relaxed seccomp and AppArmor settings are allowed only on the container
  with the name `buildkitd` that runs the pinned buildkitd image digest with the
  pinned arguments
- Every other container in the pod, in both `initContainers` and `containers`,
  must meet the `restricted` profile: run as non-root, disallow privilege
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
containers, so pod-level fields come only from Conductor: the service account,
`automountServiceAccountToken`, volumes, host networking and the pod security
context.

The policy checks Jobs as well as pods. The Job controller creates a build pod
only after the Job exists, so a policy that checked only pods would reject the
pod after Conductor's server-side apply had already succeeded, leaving a Job
with no pod and no failed check. Checking the pod template inside each Job makes
the apply itself fail, and Conductor reports the failed check. The policy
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

Tenant code runs only in build pods. Each build pod runs as its tenant's
ServiceAccount from the tenant bundle, which has no RBAC permissions and no
mounted API token.

```
conductor ServiceAccount (idealab-conductor ns)
  |
  +-- Role (idealab-conductor ns)
  |     leases: get, create, update
  |
  +-- ClusterRole (cluster-wide)
  |     pods: get, list, watch
  |     namespaces: create, delete, patch
  |     resourcequotas, networkpolicies,
  |     serviceaccounts, rolebindings: create, delete, patch
  |     clusterroles: bind  (resourceNames: conductor-build-jobs)
  |
  +-- RoleBinding in each tenant ns --> ClusterRole conductor-build-jobs
        jobs: create, patch
        secrets, configmaps: list  (metadata-only requests)

tenant ServiceAccount (tenant-<id> ns)
  |
  +-- no bindings, automountServiceAccountToken: false
```

- Conductor can create Jobs only in namespaces that hold the tenant bundle's
  RoleBinding, so it cannot create Jobs anywhere else
- Server-side apply sends a patch, so Conductor needs `patch` on Jobs as well as
  `create`
- Conductor lists Secrets and ConfigMaps in the tenant namespace to read each
  one's scope and select those that match the pushed repository. Conductor's
  list requests ask the API server for object metadata only, so the API server
  never returns secret values to Conductor. RBAC cannot grant a metadata-only
  list, so the `list` permission itself would allow reading values, and
  Conductor's requests are what keep the values out
- The `bind` permission lets Conductor create the tenant RoleBinding for
  `conductor-build-jobs` during provisioning without holding cluster-wide
  permission to create Jobs

## Open questions

- File names and repository paths for the pipeline file and the service
  container file
- Whether Conductor fetches the two files before it acquires the backlog Lease
  or while it holds the Lease
- How the pipeline file's contents reach the builder container in the build pod
- Per-tenant ResourceQuota values, sized so that 100 tenants fit on the cluster
- How the build Job reports the build's status to the GitHub Checks API after
  it starts
