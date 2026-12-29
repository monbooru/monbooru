# Contributing

This file covers monbooru and its companion repos. Start from what you want to do and follow the arrows.

AI-generated contributions that their author has obviously not reviewed or put effort into are closed without review.

```mermaid
---
config:
  layout: dagre
  flowchart:
    wrappingWidth: 220
---
flowchart LR
    start(["`**You want to...**`"])
    start --> f["`**ask a question** or **share your setup**
    → Questions`"]
    start --> a["`**report a bug** or **suggest a feature**
    → Bugs and feature requests`"]
    start --> b["`**change the code**
    → Code changes`"]
    start --> c["`**share a site, tag rules, a theme, a tagger, a plugin or an app**
    → Registry`"]

    class start hub;
    class a,b,c,f case;

    classDef hub  fill:#9d2235,stroke:#ef8f99,stroke-width:3px,color:#ffffff;
    classDef case fill:#3a161c,stroke:#ef8f99,stroke-width:1.5px,color:#ffffff;
    classDef step fill:#1a1818,stroke:#9d2235,stroke-width:1.5px,color:#e8e4e2;
    classDef ask  fill:#1a1818,stroke:#a09898,stroke-width:1px,stroke-dasharray:4 3,color:#e8e4e2;
    classDef repo fill:#1a1818,stroke:#a09898,stroke-width:1px,color:#a09898;
```

## Guidelines

These aren't rules, more the direction I try to keep monbooru and its companions in. They're what I look at first when I read an issue or a pull request, so it helps to have them in mind before starting on something.

1. **Prefer the lightweight solution.** monbooru is meant to run on a modest box at home, so I'd rather have a plain function than a new library, and the standard library than a framework. If something can be done simply with what's already there (Go, SQLite, htmx, plain CSS and JS), that's usually the version I'll go with, even if a heavier one would do a bit more.

2. **Keep things optional and separate.** monbooru works on its own: monloader, monsender, monworker and its taggers, ffmpeg, plugins and themes all add to it, but none of them is required. I think a new feature should follow the same idea, by degrading gracefully when a piece is missing and by not adding a hard dependency (a database server, a service, a runtime) that everyone has to install. When something makes sense living outside, as a plugin, a theme or a companion talking through the API, I'd rather it does.

3. **Think of the large libraries.** Something that feels instant on 1,000 images can take seconds on a million. Libraries that big do exist, so it's worth asking how a change behaves when everything grows: what runs on every page, what can wait until it's opened, what can be limited or paged. The target is a home box with spinning disks, not a server.

4. **Stay close to the core feature.** monbooru is a booru for your own files: organize, tag, search, view. A lot of good ideas sit next to that, and I'd rather say no to some of them than end up with an app that does everything a bit.

5. **The user's files are theirs.** The images, the folders and the config belong to the user, and the apps shouldn't modify, move or delete them unless the user asked for it, with a confirmation when it can't be undone.

6. **Stay local and private.** monbooru never goes on the internet, has no telemetry, and only talks to the peers the user paired. Everything online goes through monloader, and monsender asks for as few permissions as it can. A change that adds network calls, or widens what a component can reach, needs a very good reason.

7. **Fit in with what's there.** The terminal look and the simple, old-school UI are part of the project as much as the features. Following the existing style, reusing the patterns the code already has and keeping the wording plain makes a contribution much easier to review, and to keep working on afterwards.

## Questions

Questions, workflows, setups and general talk go to monbooru's [Discussions](https://github.com/monbooru/monbooru/discussions), whichever repo they are about, so answers stay public and the next person can find them.

For live chat, [MonBooru Central](https://discord.gg/t4TmGtKRzK) is a Discord server created and run by monbooru users. Bugs, feature requests and project decisions stay on GitHub, so a bug found in chat still needs an issue.

## Bugs and feature requests

```mermaid
---
config:
  layout: dagre
  flowchart:
    wrappingWidth: 220
---
flowchart TD
    want{{"You want to..."}}
    want -->|"report a bug"| bug["`**Give the details**
    the version, how you installed it, the steps to reproduce, what you expected, log lines or screenshots`"]
    want -->|"suggest a feature"| idea["`**Start from the problem**
    describe the problem or workflow first, then the solution you have in mind`"]
    bug & idea --> issue["`**Open an issue in the repo it is about**
    see the graph below`"]
    issue --> state["`**A label says where it stands**
    needs info, accepted, on hold (not for now), plugin idea (better as a plugin) or declined, then ready for main once the change is on dev. The milestone is the version it ships in.`"]
    state -->|"it leads to a change"| ship(["`**Ships** → Credit`"])

    class ship hub;
    class bug,idea,issue,state step;
    class want ask;

    classDef hub  fill:#9d2235,stroke:#ef8f99,stroke-width:3px,color:#ffffff;
    classDef case fill:#3a161c,stroke:#ef8f99,stroke-width:1.5px,color:#ffffff;
    classDef step fill:#1a1818,stroke:#9d2235,stroke-width:1.5px,color:#e8e4e2;
    classDef ask  fill:#1a1818,stroke:#a09898,stroke-width:1px,stroke-dasharray:4 3,color:#e8e4e2;
    classDef repo fill:#1a1818,stroke:#a09898,stroke-width:1px,color:#a09898;
```

```mermaid
---
config:
  layout: dagre
  flowchart:
    wrappingWidth: 220
---
flowchart LR
    about{{"It is about..."}}
    about -->|"the app, the plugin contract"| booru["`**monbooru**`"]
    about -->|"downloading, sites, reverse lookup"| loader["`**monloader**`"]
    about -->|"the browser extension"| sender["`**monsender**`"]
    about -->|"the tagging worker"| worker["`**monworker**`"]
    about -->|"the documentation"| docs["`**mondocs**`"]
    about -->|"a rule set, a tagger, the listings"| registry["`**registry**`"]
    about -->|"a plugin, theme or app someone else made"| third["`**its own tracker**`"]

    class about ask;
    class booru,loader,sender,worker,docs,registry,third repo;

    classDef hub  fill:#9d2235,stroke:#ef8f99,stroke-width:3px,color:#ffffff;
    classDef case fill:#3a161c,stroke:#ef8f99,stroke-width:1.5px,color:#ffffff;
    classDef step fill:#1a1818,stroke:#9d2235,stroke-width:1.5px,color:#e8e4e2;
    classDef ask  fill:#1a1818,stroke:#a09898,stroke-width:1px,stroke-dasharray:4 3,color:#e8e4e2;
    classDef repo fill:#1a1818,stroke:#a09898,stroke-width:1px,color:#a09898;
```

Repos: [monbooru](https://github.com/monbooru/monbooru) · [monloader](https://github.com/monbooru/monloader) · [monsender](https://github.com/monbooru/monsender) · [monworker](https://github.com/monbooru/monworker) · [mondocs](https://github.com/monbooru/mondocs) · [registry](https://github.com/monbooru/registry)

References:

- [Troubleshooting (monbooru)](https://docs.monbooru.com/advanced/troubleshooting.html)
- [Troubleshooting (monsender)](https://docs.monbooru.com/addons/monsender/troubleshooting.html)

## Code changes

```mermaid
---
config:
  layout: dagre
  flowchart:
    wrappingWidth: 220
---
flowchart TD
    size{{"How big is it?"}}
    size -->|"a small fix"| branch
    size -->|"an issue marked help wanted"| claim["`**Comment on the issue to take it**
    a maintainer assigns it to you. On an issue that is not marked help wanted, ask before you start.`"]
    size -->|"anything bigger, a new dependency, or changes across many templates or handlers"| ask["`**Open an issue first**
    say what you want to change and why, then wait for it to be marked accepted or help wanted`"]
    ask --> claim
    claim --> branch["`**Write it on a branch of your fork, off dev**
    follow the existing style, reuse the patterns the code already has, and follow any instructions given in the issue`"]
    branch --> self["`**Read every line of your diff and test it live**
    make test has to pass; in monsender, npm run build and npm run lint`"]
    self --> pr["`**Open a pull request against dev**
    put the issue it answers on the Issue: line. Verify builds and lints it, and the Go tests run when a maintainer comments /test`"]
    pr --> review{{"The review says..."}}
    review -->|"needs changes"| branch
    review -->|"declined"| declined["`Closed, with the reasons`"]
    review -->|"accepted"| ship(["`**Merged into dev, ships in the next release** → Credit`"])
    review -->|"reimplemented"| redone["`Closed and redone on my side, still credited in the changelog → Credit`"]

    class ship hub;
    class ask,claim,branch,self,pr,declined,redone step;
    class size,review ask;

    classDef hub  fill:#9d2235,stroke:#ef8f99,stroke-width:3px,color:#ffffff;
    classDef case fill:#3a161c,stroke:#ef8f99,stroke-width:1.5px,color:#ffffff;
    classDef step fill:#1a1818,stroke:#9d2235,stroke-width:1.5px,color:#e8e4e2;
    classDef ask  fill:#1a1818,stroke:#a09898,stroke-width:1px,stroke-dasharray:4 3,color:#e8e4e2;
    classDef repo fill:#1a1818,stroke:#a09898,stroke-width:1px,color:#a09898;
```

The apps have two branches. `dev` is where the work happens: it has one commit per change, the merged pull requests and the tests. `main` only holds one snapshot per release. A pull request targets `dev`, and Verify fails on any other base.

monbooru builds with cgo, for SQLite, so it needs a C compiler. Build and test with `make build` and `make test`: they pass the build tags that a bare `go build` or `go test` leaves out.

The code the apps share lives in two Go modules: [monwire](https://github.com/monbooru/monwire), the words two programs say to each other, and [moncore](https://github.com/monbooru/moncore), what an app is built on. A change that needs one of them and an app is two pull requests, both against `dev`: one in the module, one in the app. While the module's is open, the app's `go.mod` points at your branch with a `replace` line, so its checks build. The module's is merged first, then the app's, without that line.

The roadmap is on the [project board](https://github.com/orgs/monbooru/projects/4).

References:

- [Building monbooru from source](https://docs.monbooru.com/advanced/building.html)
- [Building monloader from source](https://docs.monbooru.com/addons/monloader/development.html#building-from-source)
- [REST API and tokens](https://docs.monbooru.com/advanced/api.html)
- [monloader API and error codes](https://docs.monbooru.com/addons/monloader/development.html#api-tokens)

## Registry

Site profiles, tag rule sets, themes, taggers, plugins and apps live in the [registry](https://github.com/monbooru/registry). You share one with a pull request there. For a site profile or tag rules, monloader prepares it for you.

The [registry's CONTRIBUTING](https://github.com/monbooru/registry/blob/main/CONTRIBUTING.md) has the steps.

## Credit

```mermaid
---
config:
  layout: dagre
  flowchart:
    wrappingWidth: 220
---
flowchart TD
    ship(["`**Your report, request or code ships**`"]) --> log["`**Thanked in that release's changelog**
    by your GitHub name, on the line of the change, with a link to the issue or pull request; a merged pull request keeps you as its author on dev`"]
    log --> list["`**Listed in CONTRIBUTORS**
    with each version that credits you, in bold when it includes your code`"]
    list -->|"outstanding contributions"| ack(["`**A line in the README Acknowledgements**`"])

    class ship,ack hub;
    class log,list step;

    classDef hub  fill:#9d2235,stroke:#ef8f99,stroke-width:3px,color:#ffffff;
    classDef case fill:#3a161c,stroke:#ef8f99,stroke-width:1.5px,color:#ffffff;
    classDef step fill:#1a1818,stroke:#9d2235,stroke-width:1.5px,color:#e8e4e2;
    classDef ask  fill:#1a1818,stroke:#a09898,stroke-width:1px,stroke-dasharray:4 3,color:#e8e4e2;
    classDef repo fill:#1a1818,stroke:#a09898,stroke-width:1px,color:#a09898;
```

[CONTRIBUTORS](CONTRIBUTORS.md) lists everyone credited in a release of an app, and everyone whose pull request was merged in mondocs or the registry. It is updated at each release.

## License

Contributions are accepted under the LICENSE of the repository they go to.
