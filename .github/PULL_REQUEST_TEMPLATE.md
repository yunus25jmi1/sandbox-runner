## Summary

<!-- What does this change and why? Link related issues. -->

## Changes

<!-- Bullet list of what changed. -->

## Verification

<!-- Paste the commands you ran and their output. -->

```text
go build ./...
test -z "$(gofmt -l .)" && go vet ./...
go test -race -count=1 ./...
```

## Checklist

- [ ] Tests ran with `-race` and pass
- [ ] No sleeps or raised timeouts added to hide flakiness
- [ ] `gofmt` clean and `go vet ./...` clean
- [ ] Docs updated if an API shape, error code, or behaviour changed
- [ ] No secrets, `.env`, `terraform.tfvars`, or state files committed
- [ ] Job container hardening unchanged (or explained)
