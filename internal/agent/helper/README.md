The agent on a Mac needs a Linux program that it can copy into the containers of apps. It is made here, as `relay.gz`, and
becomes a part of `cfab`:

```bash
go generate ./internal/agent
```

Releases do that by themselves. Without it, a `cfab` that is built on a Mac can run jobs, but no apps.
