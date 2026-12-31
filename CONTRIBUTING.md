# Contributing to Sambly

Thank you for helping. Bug reports, translations and pull requests are all
welcome.

## Reporting a bug

Open an [issue](https://github.com/buadamlaz/Sambly/issues) with your
distribution, the versions of Sambly and Samba (Settings > General), what you
did, what happened and what you expected. Leave out passwords, public
addresses and names you don't want to be read by everyone.

A security problem doesn't belong in an issue: see [SECURITY.md](SECURITY.md).

## Translations

Most languages have not been read by a native speaker yet, so a corrected
sentence is already a real help. The texts are in `locales/<code>/`;
[docs/I18N.md](docs/I18N.md) says how to change them and how to add a language.

## Code

For anything bigger than a fix, please open an issue first, so that no work is
done in vain. How to build: [README](README.md#build-from-source).

Before you send a pull request:

```sh
go vet ./... && go test ./...
cd frontend && npm run build     # if you changed the interface; commit web/ too
```

## Your contribution and the license

Sambly is under the [PolyForm Shield License 1.0.0](LICENSE). By sending a
contribution you confirm that

- you wrote it yourself, or have the right to contribute it, and
- you give [@buadamlaz](https://github.com/buadamlaz) a permanent, worldwide,
  free of charge and irrevocable right to use, change and distribute it as part
  of Sambly, also under other license terms, including commercial ones.

You keep the copyright to what you wrote.
