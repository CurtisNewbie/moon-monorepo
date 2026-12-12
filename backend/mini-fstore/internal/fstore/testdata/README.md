# Zip entry fixtures

Two packed archives and one AES archive, read by the entry-reader tests.

## ZipCrypto

Archives written by Info-ZIP `zip` 3.0 (macOS `/usr/bin/zip`), so the entry
reader is tested against a packer other than `yeka/zip`'s own writer. Both
archives hold the same two entries, in this order:

| Index | Name | Content | Method |
|---|---|---|---|
| 0 | `big.bin` | `"0123456789abcdef"` repeated 4096 times (65536 bytes) | stored / deflated |
| 1 | `small.txt` | `zipcrypto fixture small entry\n` | stored / deflated |

The password of both archives is `zip-fixture-pass`.

Files and commands, run in an empty directory:

```sh
python3 -c "open('big.bin','wb').write(b'0123456789abcdef' * 4096)"
printf 'zipcrypto fixture small entry\n' > small.txt
zip -0 -P zip-fixture-pass zipcrypto-stored.zip big.bin small.txt
zip -P zip-fixture-pass zipcrypto-deflated.zip big.bin small.txt
```

Info-ZIP sets the data-descriptor flag (`0x0009`), so the ZipCrypto header check
byte of these entries is the high byte of the DOS time, not of the CRC.

Both archives were checked with `unzip -P zip-fixture-pass -p <archive> <name>`
against the original files before being committed. A rebuild reproduces the
entries, their methods and the password, but not byte-for-byte: the DOS
timestamps stamp the header ciphertext.

## AES-256

`aes256.zip` is written by `yeka/zip`, the only writer here that can produce
AES, and its AES path is the one the reader keeps using. Three entries, in this
order, all encrypted with AES-256 under the password `op3n-sesame`:

| Index | Name | Content | Method |
|---|---|---|---|
| 0 | `docs/secret.txt` | `the AES entry's bytes` | deflated |
| 1 | `docs/aes-large.bin` | `"aes-256 content "` repeated 512 times (8192 bytes) | deflated |
| 2 | `docs/aes-stored.bin` | `"stored aes-256 content "` repeated 512 times (11776 bytes) | stored |

The exact command, run from `backend/mini-fstore`:

```sh
go run ./internal/fstore/testdata/gen_aes.go
```

`gen_aes.go` carries the entries, the password and the output path. A rebuild
reproduces the entries, their methods and the password, but not the bytes: every
AES entry draws a random salt.
