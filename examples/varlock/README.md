# A service that uses Varlock

This service declares its variables in a [`.env.schema`](.env.schema) for [Varlock](https://varlock.dev), and has no docuconf SDK. Varlock checks the variables when the app starts. The contract lets the platform check them before it deploys.

## 1. Export the contract

```sh
docuconf varlock export -name orders-api -o contract.cue
```

This writes [`contract.cue`](contract.cue). Commit it, and run the same command with `-check contract.cue` instead of `-o` in CI, so a changed schema cannot leave it behind.

The command runs the Varlock in the app's `node_modules`, or the one on `PATH`. It resolves no value and calls none of the schema's functions, so it needs no vault credentials.

It also prints what the contract cannot hold:

```text
warning: ALLOWED_ORIGINS: a contract's lists hold strings or whole numbers, so only Varlock checks that each item is a valid url, at boot
```

## 2. Check the platform's values

```sh
docuconf vet -contract contract.cue -values deploy/values.yaml
docuconf render -contract contract.cue -values deploy/values.yaml
```

`vet` fails on a missing `RECEIPTS_FROM` while `RECEIPTS_ENABLED` is true, a `PORT` of 80, or a secret written as a literal. Helm, Crossplane, Terraform and Pulumi use the contract as they use any other.

## 3. Start the app under Varlock

Install Varlock in the image, and start the program with it:

```dockerfile
ENTRYPOINT ["varlock", "run", "--", "node", "server.js"]
```

The image needs the `.env.schema` too. A variable the pod sets wins over the schema's value, and Varlock checks it against the same rules.

## Values Varlock fetches

A variable whose value is a function, such as `op(...)` or `exec(...)`, is optional in the contract, because Varlock supplies it. To record that in the platform's values, name the injector:

```yaml
DATABASE_URL:
  injected: {provider: varlock}
```

Nothing is rendered into the pod for it.

## How a schema maps to a contract

| Varlock | Contract |
|---|---|
| `string`, `number`, `boolean`, `enum`, `url`, `port` | `string`, `int` or `float`, `bool`, `enum`, `url`, `int` from 0 to 65535 |
| `duration` | `int`, in milliseconds. Varlock reads `30` as 30 ms and rejects `1m30s`, so none of a contract's duration encodings is safe |
| `array` | `list` of strings or whole numbers; `json` for nested arrays and records |
| `record`, `simpleObject` | `json` |
| `email`, `uuid`, `md5` | `string` with a pattern |
| `domain`, `ip`, `semver`, `isoDate`, `timeZone` | `string` |
| A required variable with a value | Optional, with that value as its default |
| `@required=eq($A, x)`, `@required=$A`, `@required=forEnv(x)` | `requiredIf`. Any other condition is a warning |
| `@sensitive` | `secret`. Its value in the schema is left out |
| The comment above a variable | `description`, then `details` after a blank line. A description is required |
| `@example`, `@docs`, `@deprecated` | `examples`, `details`, `deprecated` |
| `@internal` | Left out |

Three things to know:

- Varlock treats every variable as sensitive unless the schema says otherwise. Set `@defaultSensitive=false`, or the platform can set even `PORT` only from a Secret.
- Values in `.env.production` and other environment files are not in the contract. The command warns when there are any.
- Patterns must be RE2, so one with a lookaround or a backreference is an error.
