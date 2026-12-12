# ADR-018: Bundle signing

- Status: Proposed (written 2026-12-11 under FEAT-005.6; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D14
- Related: ADR-002, ADR-005, ADR-007, ADR-016, FR-3.1, FR-3.2, FR-3.3, FR-3.5, NFR-7
- Settled by: FEAT-005.6

## Context

A bundle decides what every Verdict instance answers. Verdict already checks that a bundle is well formed and that each file matches the hash in the manifest, but those checks only show that the bundle is consistent with itself. Anyone who can answer on the bundle URL, write the bundle file, or sit between Studio and Verdict can supply a different, equally consistent bundle. FR-3.3 asks that bundles are signed and that Verdict verifies the signature.

Forces:

- Verdict must be able to verify offline: it starts from a bundle file with no Studio reachable (FR-3.5).
- A runtime must not be able to forge a bundle. A secret shared between Studio and every Verdict would let any compromised Verdict sign.
- The bundle is content-addressed. Its identity is the SHA-256 of its bytes, and that identity is in every decision trace. Signing must not change it.
- Keys must be replaceable without stopping decisions.
- The project has no public-key infrastructure to lean on, and adding a dependency on one is a cost for every deployment.

## Options

| Option | Offline verify | Runtime cannot forge | Bundle identity unchanged | Rotation | Cost | Result |
|---|---|---|---|---|---|---|
| HMAC with a shared secret | Yes | **No** | Yes | Hard: all at once | Lowest | Rejected |
| **Detached Ed25519 signature over the bundle hash** | Yes | Yes | Yes | Verdict trusts several keys | Low: standard library only | **Adopt** |
| Signature inside the bundle (a signed manifest) | Yes | Yes | No: signing changes the bytes, so the same policies get a different hash per key | Same | Medium: a second archive format version | Rejected |
| JWS or DSSE envelope around the bundle | Yes | Yes | The envelope becomes the artifact | Same | Medium: new format, base64 of megabytes | Rejected for now |
| Sigstore (cosign, keyless) | Needs a trust root and usually a transparency log | Yes | Yes | By identity | High: external services or their self-hosted equivalents | Not now; possible later as another signer |
| TUF | Yes | Yes | Yes | Built in, with rollback and freeze protection | High: roles, metadata, expiry to operate | Not now |

## Decision

1. **Algorithm.** Ed25519. One algorithm, no negotiation: a verifier that accepts several is a verifier that can be downgraded.
2. **What is signed.** The bytes `pm-bundle-v1:` followed by the bundle identity (`sha256:` and the hex digest of the bundle bytes). Verdict computes the identity itself from the bytes it received, so a signature can only be valid for exactly those bytes. The prefix keeps a signature from meaning anything in another context.
3. **Where the signature travels.** Beside the bundle, never inside it:
   - over HTTP, in the response header `X-Bundle-Signature`;
   - on disk, in a file named as the bundle file plus `.sig`.

   The value is `ed25519:<key id>:<base64 signature>`. The key id is the first 16 hex characters of the SHA-256 of the public key; it only tells the verifier which trusted key to try.
4. **Studio signs when it serves.** The private key is the setting `studio.signing.privateKey` (a secret, normally given through `PM_STUDIO_SIGNING_PRIVATE_KEY_FILE`), an Ed25519 key in PKCS#8 PEM. Signing at serving time needs no stored signatures, so the bundle already published is signed as soon as a key is configured, and a new key takes effect at the next request.
5. **Verdict verifies before anything else.** `verdict.sync.trustedKeys` lists the public keys it trusts, each as `ed25519:<base64 of the 32 bytes>`. When the list is not empty, a bundle from the endpoint or from the bundle file is accepted only with a signature that one of those keys made. An unsigned bundle, a signature by an unknown key, a damaged signature and a signature for other bytes are all refused the same way: the bundle is rejected, the active bundle stays, and the rejection is counted and logged like any other bad bundle. The check runs before the archive is opened, so unverified bytes are never parsed.
6. **Verification is on when keys are configured.** With no trusted key, Verdict accepts unsigned bundles as before and says so in its startup log. This keeps the quickstart at one command; the security review (FEAT-005.11) decides whether production profiles should refuse to start without keys.
7. **Rotation.** Add the new public key to every Verdict, switch Studio to the new private key, then remove the old public key. Verdict trusts every listed key, so each step is safe on its own.
8. **Saved bundles.** When Verdict saves the bundle it activated (`sync.saveBundle`), it saves the signature with it, so the next start verifies the file the same way.

## Consequences

- What is trusted is the holder of the private key, which is the Studio deployment. Signing does not say who published a policy; the audit log does (FR-2.13).
- **No rollback protection** in this decision; ADR-022 adds a signed sequence and closes the replay of an old bundle to a Verdict that has a newer one. As decided here: An older bundle with its valid signature is still valid. Someone who controls the channel can serve an old bundle or hold back a new one. Closing this needs signed metadata with a version or an expiry (the TUF row above) and is left open; the bundle hash in every trace and in `verdict_bundle_info` makes a stale runtime visible.
- The private key lives in Studio's configuration. A deployment that needs it in an HSM or a cloud KMS needs a signer port; the signing code is one function behind which that can be added.
- A third-party tool can verify a bundle with any Ed25519 implementation: hash the file, prefix it, check the signature.
- The decision API and the bundle format do not change.

## To confirm

- The owner accepts Ed25519 detached signatures as the scheme, and that rollback protection is deferred.
- Whether verification should become mandatory outside development (decision 6).
