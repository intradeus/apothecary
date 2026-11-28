# The image mirror keeps no blob descriptor cache

## Why

A run's `task ci` failed in `sandbox:images` on a layer of
`golang:1.26-alpine`: `short read: expected 3853673 bytes but got 0:
unexpected EOF`, three retries, in both stages that use the image. The
run's dockerd pulls Docker Hub through the project gateway's pull-through
mirror (`workspace/gateway/registry.go`, distribution 2.8.3), and the mirror
was serving that layer with a 200, its full length, and no body.

The proxy's TTL (168h) expires one `repository@digest` at a time, and its
expiry (`registry/proxy/proxyregistry.go`, `OnBlobExpire`) does two things:
it deletes that repository's link, and it vacuums the layer's data, which
the filesystem store keeps once for every repository. A layer two images
share (an alpine base layer, say) loses its data when the first of them
expires; the other repository's link stays. With `cache: blobdescriptor:
inmemory`, the global descriptor cache still holds the layer, so a stat
through that link succeeds, `ServeBlob` writes the headers, and the read of
the missing file ends the body at zero bytes. It stays that way for that
layer until the registry child restarts.

## What now

The mirror's config has no `cache` section. A stat through a dangling link
goes to the filesystem, finds no data, and reports the layer unknown: the
proxy fetches it from Docker Hub again and stores it. The cost is a few
`stat` calls on local disk per request. The build-cache registry on :5001 is
not a proxy, nothing expires there, and it keeps its cache.

Changing the config file restarts a running mirror child (the supervisor
watches its mtime), which also clears a cache that has gone bad. To unblock a
project before its gateway is upgraded, touch the gateway's
`registry-config.yml` or restart the gateway.

## Tests

`workspace/gateway/registry_test.go`, `TestMirrorConfigHasNoDescriptorCache`.
