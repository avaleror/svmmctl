# svmm-cli

A Go CLI for the [SVMM REST API](https://github.com/virtmm/SVMM/blob/main/apps/svmm_web/lib/svmm_web/router.ex).

Build with Go 1.21 or later:

```sh
go build -o svmm-cli .
```

Create an API token in the SVMM web interface under Account → Tokens, then
provide it and the server URL through the environment:

```sh
export SVMM_URL=https://svmm.example.com
export SVMM_TOKEN='your-api-token'
./svmm-cli /me
./svmm-cli '/vms?limit=10'
printf '%s' '{"name":"example"}' | ./svmm-cli -method POST -data /clusters
```

Paths are relative to `/api/v1`. Use `-url` to override `SVMM_URL`,
`-method` for GET (the default), POST, PUT, PATCH or DELETE, and `-data`
to read a JSON request body from standard input. Options precede the path.
Responses go to stdout; API errors go to stderr and return a nonzero exit
status. Redirects are not followed. Use HTTPS to protect credentials;
HTTP is intended only for local development.
