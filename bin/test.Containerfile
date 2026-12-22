# bin/test's image: the toolchain plus staticcheck, the same pins as
# server-rebuild's bin/sr-test, with the checkout mounted at run time rather
# than copied in.
FROM docker.io/library/golang:1.27.5-alpine3.24
RUN --mount=type=cache,target=/root/.cache/go-build \
    GOTOOLCHAIN=local go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
