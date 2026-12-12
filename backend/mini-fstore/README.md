# mini-fstore

A mini file storage service. mini-fstore internally uses [miso](https://github.com/curtisnewbie/miso).

> **_This project is part of a monorepo ([https://github.com/CurtisNewbie/moon-monorepo](https://github.com/CurtisNewbie/moon-monorepo))._**

## Requirements

- ffmpeg

## Tests

```sh
go test ./...
```

Tests that need something this checkout cannot provide — a live mini-fstore, MySQL/Redis/RabbitMQ, gitignored fixtures, a seeded database, or network access — are skipped by default. Run them with `MINI_FSTORE_IT=1`:

```sh
MINI_FSTORE_IT=1 go test ./...
```

Each skipped test names what it needs in its skip message.

## Limitation

Currently, mini-fstore nodes must all share the same database and the same storage devices. Some sort of distributed file system can be used and shared among all mini-fstore nodes if necessary.

## Docs

- [Configuration](./doc/config.md)
- [Metrics](./doc/metrics.md)
- [API Doc](./doc/api.md)
- [Maintenance](./doc/maintenance.md)
- [Media Streaming](./doc/streaming.md)
- [Workflows](./doc/workflow.md)

## Tools

- File Backup Tools: [fstore_backup](https://github.com/CurtisNewbie/fstore_backup).
