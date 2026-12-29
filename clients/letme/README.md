# letme clients

[letme](https://letme.dev) picks the best tool for a job from Anchor Terminal's grades and says how to
call it. Free, no key and no account. These are its official clients: one file each, standard library
only, MIT.

| Language | File | Needs |
| --- | --- | --- |
| Python | [letme.py](letme.py) | Python 3.9 or newer |
| JavaScript | [letme.mjs](letme.mjs) | Node 18 or newer, Deno, Bun or a browser |
| Go | [letme.go](letme.go) | Go 1.21 or newer |

Copy the file into your project. In Go you can import it instead:

```
go get github.com/Anchor-Terminal/anchorlab/clients/letme
```

```python
import letme

a = letme.pick("send an sms", keyless=True)
print(a["pick"]["slug"], a["pick"].get("endpoint"), a["why"])
letme.report(a, ok=True, status=200)  # after you've called it
```

They wait and retry once when letme says it's busy. Give one a log and it keeps a line for every pick on
your side: the time, the job, what letme picked and why, and letme's signature on the answer.

The same files are at https://letme.dev/sdk/. What an answer holds: https://letme.dev/llms.txt.

## Tests

Each runs against a stub that answers as letme does, busy the first time. Nothing calls letme.dev.

```
go test ./clients/letme
cd clients/letme && python3 -m unittest && node --test
```

A bug goes on the [issue tracker](https://www.anchorterminal.com/issues/), and a security fault to
security@anchorterminal.com.
