# Call/person-message adapter

Build with `go build ./cmd/person-call`. For an interactive service client, configure
`PERSON_API_URL`, `PERSON_PUBLISHABLE_KEY`, `PERSON_ACCESS_TOKEN` and
`PERSON_DEVICE_ID` in the host environment. Authenticate with your provider's ordinary
user sign-in flow and refresh the user token there. Use a stable random device UUID.
Run `person-call help` for the supported commands.

Register once on startup, beat every minute while available, and go offline on exit.
Use a newly generated UUID for each ring or send. Reuse that UUID and the same arguments
when retrying. Supply message text on standard input and keep returned inbox contents
private. The service owns admission, scope and contact decisions. 
Publish the chosen agent entries as a JSON array with `publish REVISION`. Each object has
`entry_id` (stable UUID), `kind` ("agent"), `name` and `one_liner`. Increment the revision
when replacing the roster. An empty array withdraws it. For incoming work, check the target
against the local roster, claim the message, and deliver only when the service returns
`admitted`. Deduplicate local delivery by message ID and report completion with `finish`.
Use `reply` with the original request ID. The host supplies its agent delivery mechanism.
