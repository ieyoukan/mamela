# Application grants as reviewable data

From the repository root with the toolchain installed, run the fixed example offline.

```sh
go run ./examples/grants
```

[Main](src/main.emel) names the two example machines from [portable](../portable). The [Authorization effect](src/access.emel) takes a typed relationship between a subject and one object. Each handler binds an explicit identity to the named node. It returns data only. The two buckets are independent even though their example names match. No credentials, federation, connectivity, copying or bucket creation are implied.

- [BucketPolicy](src/bucket_policy.emel) gives the example uploader role `s3:PutObject` on exactly one object. The requested permission explicitly includes replacing that object. The example never asks for listing, deleting, setting ACLs or access to other keys. See the [S3 action reference](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-with-s3-policy-actions.html).
- [Gcs](src/gcs.emel) drafts a conditional binding for a named service account. It requires a custom role limited to `storage.objects.get`. A real administrator must independently verify the role, the bucket and [uniform bucket-level access](https://cloud.google.com/storage/docs/access-control/iam#iam-conditions). The example refuses replacement. It makes no changes to Google Cloud.

[The exporter](main.go) builds and runs the generator in Mamela's pinned WASM sandbox. It writes the [reviewed data](reviewed.json) only if the entire output agrees byte for byte with its canonical form plus one newline. The test fixture is specific to these fictional principals and objects. A matching fixture provides no operational authority. Never apply this output as a replacement for an existing bucket policy. This Pome produces review data, so it is separate from `mamela eval` and the Graph ABI.

The tests run both readers with the same recipe, compare them with direct generation and reject wildcard keys, mismatched subjects and unsupported operations. See [ADR 0024](../../docs/adr/0024-portable-capabilities-and-boundaries.md) for the separate controls needed before a provider can manage such policies.
