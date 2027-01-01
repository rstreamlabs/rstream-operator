# Changelog

## [0.8.0](https://github.com/rstreamlabs/rstream-operator/compare/v0.7.0...v0.8.0) (2026-12-28)


### Features

* add published TCP tunnels ([e34adbd](https://github.com/rstreamlabs/rstream-operator/commit/e34adbdebd46b703abb544b154469b548341bb22))
* add rstream operator ([39837e1](https://github.com/rstreamlabs/rstream-operator/commit/39837e144d5223f5ae6c845ef8316d30db99c9cc))
* **edge:** release regional operator connections ([b0aace6](https://github.com/rstreamlabs/rstream-operator/commit/b0aace6c2acb2318038dea42aaddeb77ffa474b3))
* **edge:** support regional operator connections ([5a675e6](https://github.com/rstreamlabs/rstream-operator/commit/5a675e602412f57841107d7950fd423be2645f9a))
* expose automatic and reliable datagram transports ([54eb0a3](https://github.com/rstreamlabs/rstream-operator/commit/54eb0a32ad6f9b19cdaeea32512deb8b7bda3ad5))
* **http:** configure tunnel CORS in operator resources ([#23](https://github.com/rstreamlabs/rstream-operator/issues/23)) ([057f7ab](https://github.com/rstreamlabs/rstream-operator/commit/057f7abdebfa7d33d1158e6e9de94c4e836afdf9))
* **tunnels:** project private guest policies and withdraw missing shares ([d0dc551](https://github.com/rstreamlabs/rstream-operator/commit/d0dc5517be9ed4f0ee595c19ff588dbfc1175a8b))
* **tunnels:** project private guest policies and withdraw missing shares ([6d8bb0e](https://github.com/rstreamlabs/rstream-operator/commit/6d8bb0e4f57af106b46d0887108fca744e710b0d))


### Bug Fixes

* adopt SDK address fallback and DNS family fixes ([2ef5c61](https://github.com/rstreamlabs/rstream-operator/commit/2ef5c61c56acfe9c4ab40eda297b6241c6974b03))
* adopt SDK address fallback and DNS family fixes ([44cb5a7](https://github.com/rstreamlabs/rstream-operator/commit/44cb5a7b86e57d2d34cc136da1b484a96ff06f9b))
* allocate reclaimable hostnames on the serving domain ([b3065b8](https://github.com/rstreamlabs/rstream-operator/commit/b3065b82861dd84da2c2e43c0c8f2eec799ce0f9))
* build the operator and agent with patched Go networking libraries ([5d1f420](https://github.com/rstreamlabs/rstream-operator/commit/5d1f42079ac040656bff33144d50925844679fbb))
* build the operator with the Go HTTP security patch ([322eefe](https://github.com/rstreamlabs/rstream-operator/commit/322eefeb471576345bc84d60753c3960b478c42a))
* **build:** align Go toolchain and routing fixture ([70ce61f](https://github.com/rstreamlabs/rstream-operator/commit/70ce61fe5a3ec6964151d21f180e71a41129d8df))
* **deps:** update rstream Go SDK to 1.17.1 ([aee7b3a](https://github.com/rstreamlabs/rstream-operator/commit/aee7b3ac3b44a9a411e1e6d9ab270c2d249e9fc6))
* **deps:** update rstream Go SDK to 1.18.0 ([7855629](https://github.com/rstreamlabs/rstream-operator/commit/785562942daa37e601cc8e07c00341494bec61e3))
* **operator:** preserve stable tunnel addresses through regional engines ([99ff848](https://github.com/rstreamlabs/rstream-operator/commit/99ff8480686d3177e24d69d1d70f3f6cdd150793))
* **operator:** reuse the tunnel hostname assigned by the engine ([0487c60](https://github.com/rstreamlabs/rstream-operator/commit/0487c609ee66a1acd5b6ac3db2bf26386b8760b4))
* **packaging:** publish Artifact Hub metadata ([b925b56](https://github.com/rstreamlabs/rstream-operator/commit/b925b56469affae17404c29192003adaa125c3a2))
* **packaging:** publish Helm chart to OCI ([c484a9f](https://github.com/rstreamlabs/rstream-operator/commit/c484a9fdaaafabd4c0bc514fc17cb3efa167f317))
* preserve relay responses and isolate controller cleanup ([#40](https://github.com/rstreamlabs/rstream-operator/issues/40)) ([efa25a5](https://github.com/rstreamlabs/rstream-operator/commit/efa25a51a736172ff47dc05d02d0839e7180751f))
* propagate DTLS v3.1.15 to the operator ([84c8f5d](https://github.com/rstreamlabs/rstream-operator/commit/84c8f5d52b54ecedead809ecff6129db4f7684d3))
* publish operator image for rstream platforms ([eaa2be7](https://github.com/rstreamlabs/rstream-operator/commit/eaa2be74a8edf40fbdd831d305e9bdc40ee45c5a))
* recover from transient project and tunnel failures ([#39](https://github.com/rstreamlabs/rstream-operator/issues/39)) ([b5387ea](https://github.com/rstreamlabs/rstream-operator/commit/b5387eabf58a8505eea0848fdb0c8b18428d54ae))
* **release:** find draft candidates through the release listing ([#27](https://github.com/rstreamlabs/rstream-operator/issues/27)) ([c10bdc3](https://github.com/rstreamlabs/rstream-operator/commit/c10bdc3f1b57dba12dcb52fb8b19e6cb53f111f4))
* **samples:** wait for the HTTP server before admitting traffic ([3c79a32](https://github.com/rstreamlabs/rstream-operator/commit/3c79a32cb028d7d96a0782b407586cb88763b02a))

## [0.7.0](https://github.com/rstreamlabs/rstream-operator/compare/v0.6.3...v0.7.0) (2026-12-28)

### Guest access

* Projects in the guest access pilot can restrict a published HTTP tunnel to invited visitors. Set `spec.http.auth.guest` to an email domain or organization, or reference a Kubernetes Secret for individual addresses or a shared password. [Guest access](https://github.com/rstreamlabs/rstream-operator/blob/main/docs/003-api-reference.md#guest-access)
* Replacing the policy Secret restarts the agent Pod. A missing Secret or key takes the tunnel offline until you restore it.

### Upgrade

* Upgrade self-hosted Engines to a version that supports protocol 1.4.8 before updating agents, including those for private tunnels. Apply the updated CRD before upgrading the controller and agent together. Helm leaves existing CRDs in place.

### Samples

* The HTTP server example waits for the server to accept requests before routing traffic to the Pod.

## [0.6.3](https://github.com/rstreamlabs/rstream-operator/compare/v0.6.2...v0.6.3) (2026-12-12)


### Bug Fixes

* build the operator and agent with patched Go networking libraries ([5d1f420](https://github.com/rstreamlabs/rstream-operator/commit/5d1f42079ac040656bff33144d50925844679fbb))
* build the operator with the Go HTTP security patch ([322eefe](https://github.com/rstreamlabs/rstream-operator/commit/322eefeb471576345bc84d60753c3960b478c42a))
* preserve relay responses and isolate controller cleanup ([#40](https://github.com/rstreamlabs/rstream-operator/issues/40)) ([efa25a5](https://github.com/rstreamlabs/rstream-operator/commit/efa25a51a736172ff47dc05d02d0839e7180751f))
* propagate DTLS v3.1.15 to the operator ([84c8f5d](https://github.com/rstreamlabs/rstream-operator/commit/84c8f5d52b54ecedead809ecff6129db4f7684d3))
* recover from transient project and tunnel failures ([#39](https://github.com/rstreamlabs/rstream-operator/issues/39)) ([b5387ea](https://github.com/rstreamlabs/rstream-operator/commit/b5387eabf58a8505eea0848fdb0c8b18428d54ae))

## [0.6.2](https://github.com/rstreamlabs/rstream-operator/compare/v0.6.1...v0.6.2) (2026-11-06)


### Bug Fixes

* Preserve a published tunnel’s stable address when using a regional Engine and after restarting the agent Pod. [#30](https://github.com/rstreamlabs/rstream-operator/pull/30)

## [0.6.1](https://github.com/rstreamlabs/rstream-operator/compare/v0.6.0...v0.6.1) (2026-11-05)


### Bug Fixes

* **release:** find draft candidates through the release listing ([#27](https://github.com/rstreamlabs/rstream-operator/issues/27)) ([c10bdc3](https://github.com/rstreamlabs/rstream-operator/commit/c10bdc3f1b57dba12dcb52fb8b19e6cb53f111f4))

## [0.6.0](https://github.com/rstreamlabs/rstream-operator/compare/v0.5.2...v0.6.0) (2026-10-23)


### Features

* **http:** configure tunnel CORS in operator resources ([#23](https://github.com/rstreamlabs/rstream-operator/issues/23)) ([057f7ab](https://github.com/rstreamlabs/rstream-operator/commit/057f7abdebfa7d33d1158e6e9de94c4e836afdf9))


### Bug Fixes

* adopt SDK address fallback and DNS family fixes ([2ef5c61](https://github.com/rstreamlabs/rstream-operator/commit/2ef5c61c56acfe9c4ab40eda297b6241c6974b03))
* adopt SDK address fallback and DNS family fixes ([44cb5a7](https://github.com/rstreamlabs/rstream-operator/commit/44cb5a7b86e57d2d34cc136da1b484a96ff06f9b))

## [0.5.2](https://github.com/rstreamlabs/rstream-operator/compare/v0.5.1...v0.5.2) (2026-08-12)


### Bug Fixes

* **packaging:** publish Artifact Hub metadata ([b925b56](https://github.com/rstreamlabs/rstream-operator/commit/b925b56469affae17404c29192003adaa125c3a2))

## [0.5.1](https://github.com/rstreamlabs/rstream-operator/compare/v0.5.0...v0.5.1) (2026-08-05)


### Bug Fixes

* **packaging:** publish Helm chart to OCI ([1076bc3](https://github.com/rstreamlabs/rstream-operator/commit/1076bc35412653a0c20926efd53cb4768df28e8a))

## [0.5.0](https://github.com/rstreamlabs/rstream-operator/compare/v0.4.0...v0.5.0) (2026-08-01)


### Features

* **edge:** release regional operator connections ([f060cb7](https://github.com/rstreamlabs/rstream-operator/commit/f060cb7b3ccaa9e901ef020622abe0a32b438a90))
* **edge:** support regional operator connections ([9e9f488](https://github.com/rstreamlabs/rstream-operator/commit/9e9f488286f60571016de816dc7fd5a4200c6fb8))


### Bug Fixes

* **build:** align Go toolchain and routing fixture ([d01626f](https://github.com/rstreamlabs/rstream-operator/commit/d01626f6c33f671339c6cd7ee41b8be87f4d54bb))

## [0.4.0](https://github.com/rstreamlabs/rstream-operator/compare/v0.3.0...v0.4.0) (2026-07-18)


### Features

* add published TCP tunnels ([de854e4](https://github.com/rstreamlabs/rstream-operator/commit/de854e4227fe75b295e9f1a6ded07da4034e89fd))

## [0.3.0](https://github.com/rstreamlabs/rstream-operator/compare/v0.2.3...v0.3.0) (2026-07-11)


### Features

* expose automatic and reliable datagram transports ([cc16432](https://github.com/rstreamlabs/rstream-operator/commit/cc16432e7a3cdb26da04b804f2e0398ba5058232))

## [0.2.3](https://github.com/rstreamlabs/rstream-operator/compare/v0.2.2...v0.2.3) (2026-05-26)


### Bug Fixes

* **deps:** update rstream Go SDK to 1.18.0 ([9087687](https://github.com/rstreamlabs/rstream-operator/commit/9087687a5d91a80d60e2f353efd8cde7b7a1e349))

## [0.2.2](https://github.com/rstreamlabs/rstream-operator/compare/v0.2.1...v0.2.2) (2026-05-24)


### Bug Fixes

* **deps:** update rstream Go SDK to 1.17.1 ([6a9edfb](https://github.com/rstreamlabs/rstream-operator/commit/6a9edfba46bdbf715e5c51263cad955960c97a06))

## [0.2.1](https://github.com/rstreamlabs/rstream-operator/compare/v0.2.0...v0.2.1) (2026-05-17)


### Bug Fixes

* publish operator image for rstream platforms ([4b05753](https://github.com/rstreamlabs/rstream-operator/commit/4b05753dca5c29fbafcaee7475ddd534ec258d52))

## [0.2.0](https://github.com/rstreamlabs/rstream-operator/releases/tag/v0.2.0) (2026-05-17)


### Features

* add rstream operator ([39837e1](https://github.com/rstreamlabs/rstream-operator/commit/39837e144d5223f5ae6c845ef8316d30db99c9cc))
