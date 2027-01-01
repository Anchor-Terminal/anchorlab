# Security

The lab runs programs a model wrote after reading strangers' text, against strangers' servers. A way
round any wall in it is worth telling us about.

Write to security@anchorterminal.com. Please don't open an issue or a pull request for a hole
nobody has fixed yet: this repository is public, and the machine it runs on is updated after it.

What we most want to hear about:

- a tool, an API or its description that gets the lab to call an address it shouldn't, call a tool
  that changes something, or stop working;
- text that reaches a model as anything but plain words (`plain/`);
- a program that gets out of its cell (`cell/`, `systemd/anchor-lab-cell@.service`);
- a server that gets out of its pen, or a package that puts a file or runs a line outside one (`pen/`, `pkgs/`,
  `systemd/anchor-lab-pen@.service`);
- a key we hold for a server showing up in a prompt, a program, a result or a log (`seal/`,
  `gateway/`);
- a request the stats service acts on that the site didn't sign (`stats/`).

A tool that asks the model for something in ordinary words, and is listened to, is expected.
DESIGN.md ("Who is trusted", and "A stranger's text reaches a model as words and nothing else")
says what limits it. If you get past those limits, that's a hole.
