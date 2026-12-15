# factoryd plus git, for the read-only definition factory.
# factoryd:dev has no git binary. This image copies that binary onto the
# same Alpine the worker build uses, which is the one that ships
# git=2.54.1-r0 and ca-certificates=20261020-r0. The checkout directory
# is writable by uid 65532 so a fresh volume inherits that owner.
FROM golang:1.26.12-alpine3.24@sha256:331a6c8bb44067c328e5bf9b1dece056b1583432ece8f14fd160166c12fc98ef

RUN apk add --no-cache \
    ca-certificates=20261020-r0 \
    git=2.54.1-r0

COPY --from=factoryd:dev /factoryd /factoryd
COPY entrypoint.sh /entrypoint.sh

# The named volume mounts the parent. A new volume inherits this owner,
# and defsync renames the definition directory inside it.
RUN mkdir -p /var/lib/factory \
    && chown -R 65532:65532 /var/lib/factory \
    && chmod 755 /entrypoint.sh

USER 65532:65532
ENTRYPOINT ["/entrypoint.sh"]
