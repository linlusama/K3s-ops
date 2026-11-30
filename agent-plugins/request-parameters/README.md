# Spring JSON request parameters for SkyWalking 9.8.0

This extension observes the already decoded Spring MVC `@RequestBody` argument,
or the emission that Spring WebFlux resolves as a body argument. It does not read
the servlet input stream, subscribe to a publisher, block or build a second copy
of a request pipeline. Credentials are masked before the agent sends a tag to OAP.
DTO fields are read without invoking application getters. The capture has limits
on depth, count, scalar length and encoded size. It preserves integer IDs.

Build with JDK 17+ and the **same** SkyWalking 9.8.0 agent JAR used by the runtime:

```sh
./build.sh /path/to/skywalking-agent.jar
```

`package_config.py` defaults to DEV. Use `--namespace test-b` to produce
`config/skywalking/request-parameters-plugin-test-b.yaml`; the matching policy is
`config/skywalking/parameter-capture-test-b.yaml`. Apply the namespace-specific
plugin ConfigMap and capture policy before updating approved apps one at a time.
Keep each workload's existing update strategy. For Dubbo applications, verify
healthy provider registrations before restarting consumers; a Ready Pod alone
does not prove its registration remains present in Nacos. Keep the original
`plugins` and `activations` folders in `SW_MOUNT_FOLDERS`. The additional optional
directory mount is `/opt/k3sops-skywalking-plugins`; do not use a subPath file mount.
`SW_K3SOPS_CAPTURE_REQUEST_BODY=true` is required to capture. Updating a ConfigMap
does not reload Java classes: a controlled Pod rollout is necessary.

The self-test uses the actual application versions of Spring MVC/WebFlux,
Jackson and Reactor, alongside the real agent. It verifies masking, large IDs,
size limits, original return values and a single reactive subscription and exclusion of streaming inputs. Verify
both emitted traces in OAP before changing a business workload.

Captured data is the decoded argument, not the byte-for-byte HTTP payload.
Unparseable bodies, binary uploads, request streams, framework objects and
Flux streaming inputs and arbitrary reactive types are not exported. Gateway forwarding filters alone do
not decode a controller argument; inspect the downstream application entry for
that request. Requests rejected before body conversion and previously uncollected
historical traces cannot provide a captured body. The plugin does not change
business log formats or add trace IDs to application logging.

Plugin ConfigMaps are immutable and versioned. A rollout switches the mount to
the new ConfigMap; existing agent class loaders keep their original archive.
Retain the previous ConfigMap for workload rollback.
