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
    start --> a["`**report a bug** or **suggest a feature**
    → Report it`"]
    start --> f["`**ask a question** or **share your setup**
    → Ask a question`"]
    start --> b["`**change the code**
    → Change the code`"]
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

2. **Keep things optional and separate.** monbooru works on its own: monloader, monsender, the taggers, ffmpeg, plugins and themes all add to it, but none of them is required. I think a new feature should follow the same idea, by degrading gracefully when a piece is missing and by not adding a hard dependency (a database server, a service, a runtime) that everyone has to install. When something makes sense living outside, as a plugin, a theme or a companion talking through the API, I'd rather it does.

3. **Think of the large libraries.** Something that feels instant on 1,000 images can take seconds on a million. Libraries that big do exist, so it's worth asking how a change behaves when everything grows: what runs on every page, what can wait until it's opened, what can be limited or paged. The target is a home box with spinning disks, not a server.

4. **Stay close to the core feature.** monbooru is a booru for your own files: organize, tag, search, view. A lot of good ideas sit next to that, and I'd rather say no to some of them than end up with an app that does everything a bit.

5. **The user's files are theirs.** The images, the folders and the config belong to the user, and the apps shouldn't modify, move or delete them unless the user asked for it, with a confirmation when it can't be undone.

6. **Stay local and private.** monbooru never goes on the internet, has no telemetry, and only talks to the peers the user paired. Everything online goes through monloader, and monsender asks for as few permissions as it can. A change that adds network calls, or widens what a component can reach, needs a very good reason.

7. **Fit in with what's there.** The terminal look and the simple, old-school UI are part of the project as much as the features. Following the existing style, reusing the patterns the code already has and keeping the wording plain makes a contribution much easier to review, and to keep working on afterwards.

## Ask a question

Questions, workflows, setups and general talk go to [Discussions](https://github.com/monbooru/monbooru/discussions), for every repo, so answers stay public and the next person can find them.

For live chat, [MonBooru Central](https://discord.gg/t4TmGtKRzK) is a Discord server created and run by monbooru users. Bugs, feature requests and project decisions stay on GitHub, so a bug found in chat still needs an issue.

## Report it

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
    version, binary or Docker, steps to reproduce, what you expected, log lines or screenshots`"]
    want -->|"suggest a feature"| idea["`**Start from the problem**
    describe the problem or workflow first, then the solution you have in mind`"]
    bug & idea --> issue["`**Open an issue in the repo it is about**
    see the graph below`"]
    issue --> state["`**A label says where it stands**
    accepted, needs info or declined, on hold when it is not for now, then ready for main once the change is on dev; a milestone is the version it ships in`"]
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

- [Troubleshooting (monbooru)](https://monbooru.github.io/mondocs/advanced/troubleshooting.html)
- [Troubleshooting (monsender)](https://monbooru.github.io/mondocs/addons/monsender/troubleshooting.html)

## Change the code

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
    a maintainer assigns it to you; on any other issue, ask first.`"]
    size -->|"anything bigger, a new dependency, or changes across many templates or handlers"| ask["`**Open an issue first**
    say what and why, wait for it to be marked accepted or help wanted`"]
    ask --> claim
    claim --> branch["`**Write it on a branch of your fork, off dev**
    follow the existing style, reuse the patterns the code already has, and follow any instructions given in the issue`"]
    branch --> self["`**Read every line of your diff and test it live**
    make test has to pass`"]
    self --> pr["`**Open a pull request against dev**
    name the issue it answers on the Issue: line; Verify builds and lints it; the Go tests run when a maintainer comments /test`"]
    pr --> review{{"Review answers in the pull request"}}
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

Two branches. `dev` is where the work happens: one commit per change, the pull requests merged in, and the Go tests. `main` holds one snapshot per release. So check that a pull request targets `dev`.

monbooru builds with cgo, for SQLite: it needs a C compiler, and `make build` and `make test` pass the build tags.

The code the apps share lives in two Go modules: [monwire](https://github.com/monbooru/monwire), the words two programs say to each other, and [moncore](https://github.com/monbooru/moncore), what an app is built on. A change that needs one of them and an app is two pull requests; that module's CONTRIBUTING says how.

See [project board](https://github.com/orgs/monbooru/projects/4) for the roadmap.

References:

- [Building monbooru from source](https://monbooru.github.io/mondocs/advanced/building.html)
- [Building monloader from source](https://monbooru.github.io/mondocs/addons/monloader/development.html#building-from-source)
- [REST API and tokens](https://monbooru.github.io/mondocs/advanced/api.html)
- [monloader API and error codes](https://monbooru.github.io/mondocs/addons/monloader/development.html#api-tokens)

## Registry

Site profiles, tag rule sets, themes, taggers, plugins and apps live in the [registry](https://github.com/monbooru/registry). Sharing one is a pull request there, which monloader writes for you for a site profile or tag rules.

The [registry's CONTRIBUTING](https://github.com/monbooru/registry/blob/main/CONTRIBUTING.md) says how.

## Credit

```mermaid
---
config:
  layout: dagre
  flowchart:
    wrappingWidth: 220
---
flowchart LR
    ship(["`**Your report, request or code ships**`"]) --> log["`**Credited in that release's changelog**
    a thanks line linking the issue or pull request; a merged pull request keeps you as its author on dev`"]
    log -->|"outstanding contributions"| ack(["`**A line in the README Acknowledgements**`"])

    class ship,ack hub;
    class log step;

    classDef hub  fill:#9d2235,stroke:#ef8f99,stroke-width:3px,color:#ffffff;
    classDef case fill:#3a161c,stroke:#ef8f99,stroke-width:1.5px,color:#ffffff;
    classDef step fill:#1a1818,stroke:#9d2235,stroke-width:1.5px,color:#e8e4e2;
    classDef ask  fill:#1a1818,stroke:#a09898,stroke-width:1px,stroke-dasharray:4 3,color:#e8e4e2;
    classDef repo fill:#1a1818,stroke:#a09898,stroke-width:1px,color:#a09898;
```

## License

Contributions are accepted under the repository LICENSE.
