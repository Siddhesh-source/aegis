# Contract cases

`cases.json` says what Seki answers, for every interface and every SDK. A runner starts a node with the two namespaces in this folder and the clients at the top of the file. It then takes the cases in order.

- `RUN` in a value or a request ID stands for text of the runner's own, so that two runs do not share a limit.
- `want` names the fields that must be equal. `error` stands for the whole answer.
- `batch` and `results` replace `request` and `want`.
- `bearer` replaces the token of the client.

What a case cannot show, such as a backend that is away, is tested in [`internal/node`](../../internal/node).
