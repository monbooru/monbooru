# ![Monbooru](/.github/assets/banner.webp)

Your own private, lightweight and fast booru: a Danbooru-style tag-based gallery for your local media.

Organize images, videos, animated GIFs and manga archives in one searchable library. Tag media by hand or automatically with local ONNX models, manage tag relationships and provenance, and search by tags, metadata and more.
On its own, Monbooru never touches the internet. Two optional companions add additional features: [monloader](https://github.com/monbooru/monloader) downloads from boorus and looks up your images online, and [monworker](https://github.com/monbooru/monworker) runs the auto-tagging models, on this machine or another.

**[Demo](https://demo.monbooru.com/)** · **[Documentation](https://docs.monbooru.com/)** · **[Install](#install)** · **[Releases](https://github.com/monbooru/monbooru/releases)** · **[Changelog](CHANGELOG.md)**

<table>
  <tr>
    <td><img src="/.github/assets/gallery.webp" width="400"/></td>
    <td><img src="/.github/assets/image.webp" width="400"/></td>
  </tr>
  <tr>
    <td><img src="/.github/assets/sd.webp" width="400"/></td>
    <td><img src="/.github/assets/tags.webp" width="400"/></td>
  </tr>
  <tr>
    <td><img src="/.github/assets/inbox.webp" width="400"/></td>
    <td><img src="/.github/assets/compare.webp" width="400"/></td>
  </tr>
</table>

## Features

### Library

- **Formats**: JPEG, PNG, WebP, AVIF, JPEG XL, GIF, MP4, M4V and WebM, plus CBZ/ZIP archives read as a single item in a built-in manga reader
- **File watcher** that picks up new, moved and deleted files within seconds; browser upload; SHA-256 deduplication
- **File naming**: templates set the name and folder of incoming files, from their date, size, hash, origin and more; the same templates rename a selection, or the whole library in one pass
- **Inbox**: new images wait in the inbox until you've reviewed and tagged them
- **Scheduled maintenance**: a daily pass, each step optional, that syncs the gallery, auto-tags the new images, finds related images, and looks up sources through monloader
- **Multiple galleries** in one instance, each with its own folders and database; per-gallery export and import; transfer images from one gallery to another
- **Import** from supported booru applications

### Tags

- **Tag management**: merge duplicates, aliases, implications, custom categories, cleanup tools, global tags shared by every gallery; a page per tag with your note, links and a usage graph
- **Tag provenance**: each tag remembers what applied it (you, a tagger, a booru); view, map, search and remove tags by source, and reject a tag to keep it off every image
- **Rating tags** (general / sensitive / questionable / explicit), with a SFW ceiling in the footer that hides anything rated above it
- **Meta tags** set automatically from the file itself, under Danbooru's names: `highres`, `absurdres`, `animated`, `sound` and more
- **Auto-tagging** with ONNX models (WD14 SwinV2, animetimm EVA02, JoyTag, Camie v2, PixAI, or any compatible model), on CPU or GPU, on this machine or on others through monworker; several models can run together, on videos and archive pages too

### Browse and search

- **Gallery** with folder tree, favorites, collections, related-image suggestions, animated previews on hover, and a media viewer with zoom, video controls and a slideshow of a search or a selection
- **Search** with wildcards, OR, parentheses, exclusions, sort terms, saved searches, and filters on folder, date, size, dimensions, category, generation settings, and more
- **Batch operations** on a selection or a whole search: add or remove tags, rename, move, delete, auto-tag, set collection or source, download as a zip, and more
- **Keyboard-driven**: shortcuts on every page, from grid navigation to batch actions; press `?` in the app for the full list
- **On a phone**: layouts made for a small screen, and swipe between images

### Image details

- **Sources and provenance**: several sources per image, artist commentary, note boxes, and your own notes
- **Image relations**: duplicates, alternates, version chains, derivatives; near-duplicate detection with a side-by-side review and cleanup tools
- **AI generation metadata** from A1111/Forge and ComfyUI: prompts, models, seeds, full workflows

### Access and integrations

- **Optional password login**
- **REST API** with scoped tokens, an OpenAPI spec, and built-in docs
- **Booru client apps**: a read-only Danbooru-compatible address per gallery, for Boorusama, LoliSnatcher, Grabber and others
- **Plugins and themes** from the [monbooru registry](https://github.com/monbooru/registry) or your own folder; a plugin can add new features, with its own buttons, panels and pages
- **Downloads, reverse lookup and installs from the registry** through the optional [monloader](#related-applications) companion

## Install

Monbooru runs on Linux (x86_64, arm64) and Windows (x86_64). Once started, it's at `http://localhost:8455`.

### Docker

Edit the volume paths in [`docker/docker-compose.yml`](docker/docker-compose.yml), then run `docker compose up -d`.

The image tag sets where local auto-tagging runs:

- `latest`: on the CPU
- `latest-cuda`: on an NVIDIA GPU
- `latest-webgpu`: on an AMD or Intel GPU
- `latest-lite`: without monworker, for no auto-tagging or a separate worker you run yourself

### Download

Download a build for your system from the [releases](https://github.com/monbooru/monbooru/releases), unpack it, and run it; a browser opens on a short setup page.

Each build comes as **bundled**, with monworker for local auto-tagging, or **lite**, without it. Beside the portable archives, Windows builds also ship as an installer, Linux bundled builds as an AppImage and as a Flatpak.

### Next steps

The [documentation](https://docs.monbooru.com/) covers the first steps.

## Warning

> **Intended for trusted local network use.** Monbooru is not designed to be exposed directly to the public internet. If you need remote access, use an appropriately secured private network.

## Technical overview

Monbooru is a single self-contained Go binary, web assets embedded, with few dependencies. Each gallery is one SQLite file: no database server, no cache layer, nothing else to run. Your images stay ordinary files and folders; the database and thumbnails live in a separate data directory, so backing up means copying that directory, and removing monbooru leaves your images where they were. The UI is server-rendered with htmx, with no JS framework and no frontend build step.

## Related applications

How Monbooru and its optional companions fit together:

```mermaid
---
config:
  layout: dagre
  flowchart:
    wrappingWidth: 200
---
flowchart LR
    web["`- Any booru or gallery supported by gallery-dl
- Direct image URL`"]
    ptr["`Hydrus
Public Tag Repository`"]
    sender["`**monsender**
browser extension`"]
    loader["`**monloader**
downloader`"]
    booru(["`**monbooru**
Your self-hosted booru`"])
    worker["`**monworker**
Machine Learning worker`"]

    web -->|browse| sender
    sender -->|send URL| loader
    web -->|paste URL| loader
    loader -->|push images, tags, source| booru

    booru -.->|look up a file| loader
    loader -.->|reverse lookup| web
    ptr <-.->|sync tags, contribute back| loader
    worker <-.->|auto-tagging| booru

    classDef hub  fill:#9d2235,stroke:#ef8f99,stroke-width:3px,color:#ffffff;
    classDef tool fill:#1a1818,stroke:#9d2235,stroke-width:1.5px,color:#e8e4e2;
    classDef src  fill:#1a1818,stroke:#a09898,stroke-width:1px,color:#a09898;

    class booru hub;
    class sender,loader,worker tool;
    class web,ptr src;
```

- **monbooru**: this application; organizes, tags, and serves your collection.
- **[monloader](https://github.com/monbooru/monloader)**: downloader; fetches images and their tags from the web into monbooru, and finds tags for the files already in it.
- **[monsender](https://github.com/monbooru/monsender)**: browser extension; sends the URL of the page you're browsing to monloader.
- **[monworker](https://github.com/monbooru/monworker)**: Machine Learning worker; runs the auto-tagging models for monbooru and the models its plugins ask for, on the same machine or on another one.
- **[monbooru registry](https://github.com/monbooru/registry)**: themes, taggers, plugins, rule sets, site profiles and apps shared by the community.

## Contributing

Bug reports, ideas and pull requests are welcome.

See [CONTRIBUTING](CONTRIBUTING.md) for more information.

Bugs and feature requests go in the GitHub issue tracker.

Feel free to ask questions or discuss your setup in [Discussions](https://github.com/monbooru/monbooru/discussions), or on MonBooru Central, the community-run Discord.

<p align="center">
<a href="https://discord.gg/t4TmGtKRzK"><img src="/.github/assets/discord.webp" width="640" alt="MonBooru Central, the community-run Discord. Join"/></a>
</p>

## License

[AGPL-3.0](LICENSE).

## Acknowledgements

These cover monbooru and its companion repos ([monloader](https://github.com/monbooru/monloader), [monworker](https://github.com/monbooru/monworker), [monsender](https://github.com/monbooru/monsender), [mondocs](https://github.com/monbooru/mondocs), [monbooru registry](https://github.com/monbooru/registry)).

Thanks to everyone listed in [CONTRIBUTORS](CONTRIBUTORS.md), whether they helped once or many times, and special thanks to [@gary-host-laptop](https://github.com/gary-host-laptop), [@CeareDelafont](https://github.com/CeareDelafont) and [@IkariDevGIT](https://github.com/IkariDevGIT) for their outstanding contributions.

<!-- contributors -->
<p align="center">
<a href="https://github.com/283375" title="@283375"><img src="https://github.com/283375.png?size=96" width="48" height="48" alt="@283375"></a>
<a href="https://github.com/abau2002" title="@abau2002"><img src="https://github.com/abau2002.png?size=96" width="48" height="48" alt="@abau2002"></a>
<a href="https://github.com/CeareDelafont" title="@CeareDelafont"><img src="https://github.com/CeareDelafont.png?size=96" width="48" height="48" alt="@CeareDelafont"></a>
<a href="https://github.com/classymonkey" title="@classymonkey"><img src="https://github.com/classymonkey.png?size=96" width="48" height="48" alt="@classymonkey"></a>
<a href="https://github.com/cobalt-technicals" title="@cobalt-technicals"><img src="https://github.com/cobalt-technicals.png?size=96" width="48" height="48" alt="@cobalt-technicals"></a>
<a href="https://github.com/dabori-creator" title="@dabori-creator"><img src="https://github.com/dabori-creator.png?size=96" width="48" height="48" alt="@dabori-creator"></a>
<a href="https://github.com/dpusceddu" title="@dpusceddu"><img src="https://github.com/dpusceddu.png?size=96" width="48" height="48" alt="@dpusceddu"></a>
<a href="https://github.com/DraconicDragon" title="@DraconicDragon"><img src="https://github.com/DraconicDragon.png?size=96" width="48" height="48" alt="@DraconicDragon"></a>
<a href="https://github.com/drunkenpeleg" title="@drunkenpeleg"><img src="https://github.com/drunkenpeleg.png?size=96" width="48" height="48" alt="@drunkenpeleg"></a>
<a href="https://github.com/ElectricTea" title="@ElectricTea"><img src="https://github.com/ElectricTea.png?size=96" width="48" height="48" alt="@ElectricTea"></a>
<a href="https://github.com/elmogard" title="@elmogard"><img src="https://github.com/elmogard.png?size=96" width="48" height="48" alt="@elmogard"></a>
<a href="https://github.com/gary-host-laptop" title="@gary-host-laptop"><img src="https://github.com/gary-host-laptop.png?size=96" width="48" height="48" alt="@gary-host-laptop"></a>
<a href="https://github.com/GenCreamer" title="@GenCreamer"><img src="https://github.com/GenCreamer.png?size=96" width="48" height="48" alt="@GenCreamer"></a>
<a href="https://github.com/GideonLovecraft" title="@GideonLovecraft"><img src="https://github.com/GideonLovecraft.png?size=96" width="48" height="48" alt="@GideonLovecraft"></a>
<a href="https://github.com/GreatestFool" title="@GreatestFool"><img src="https://github.com/GreatestFool.png?size=96" width="48" height="48" alt="@GreatestFool"></a>
<a href="https://github.com/Hamuko" title="@Hamuko"><img src="https://github.com/Hamuko.png?size=96" width="48" height="48" alt="@Hamuko"></a>
<a href="https://github.com/hypentilation" title="@hypentilation"><img src="https://github.com/hypentilation.png?size=96" width="48" height="48" alt="@hypentilation"></a>
<a href="https://github.com/IkariDevGIT" title="@IkariDevGIT"><img src="https://github.com/IkariDevGIT.png?size=96" width="48" height="48" alt="@IkariDevGIT"></a>
<a href="https://github.com/ivabus" title="@ivabus"><img src="https://github.com/ivabus.png?size=96" width="48" height="48" alt="@ivabus"></a>
<a href="https://github.com/IZA09" title="@IZA09"><img src="https://github.com/IZA09.png?size=96" width="48" height="48" alt="@IZA09"></a>
<a href="https://github.com/JakubGrobelny" title="@JakubGrobelny"><img src="https://github.com/JakubGrobelny.png?size=96" width="48" height="48" alt="@JakubGrobelny"></a>
<a href="https://github.com/jamesmoore" title="@jamesmoore"><img src="https://github.com/jamesmoore.png?size=96" width="48" height="48" alt="@jamesmoore"></a>
<a href="https://github.com/JustRoxy" title="@JustRoxy"><img src="https://github.com/JustRoxy.png?size=96" width="48" height="48" alt="@JustRoxy"></a>
<a href="https://github.com/koyumeishi" title="@koyumeishi"><img src="https://github.com/koyumeishi.png?size=96" width="48" height="48" alt="@koyumeishi"></a>
<a href="https://github.com/LuxF3rre" title="@LuxF3rre"><img src="https://github.com/LuxF3rre.png?size=96" width="48" height="48" alt="@LuxF3rre"></a>
<a href="https://github.com/Mar2ck" title="@Mar2ck"><img src="https://github.com/Mar2ck.png?size=96" width="48" height="48" alt="@Mar2ck"></a>
<a href="https://github.com/maulana-md" title="@maulana-md"><img src="https://github.com/maulana-md.png?size=96" width="48" height="48" alt="@maulana-md"></a>
<a href="https://github.com/mtp-lac" title="@mtp-lac"><img src="https://github.com/mtp-lac.png?size=96" width="48" height="48" alt="@mtp-lac"></a>
<a href="https://github.com/NanZan07" title="@NanZan07"><img src="https://github.com/NanZan07.png?size=96" width="48" height="48" alt="@NanZan07"></a>
<a href="https://github.com/ndiruhniu" title="@ndiruhniu"><img src="https://github.com/ndiruhniu.png?size=96" width="48" height="48" alt="@ndiruhniu"></a>
<a href="https://github.com/NidoTojo8" title="@NidoTojo8"><img src="https://github.com/NidoTojo8.png?size=96" width="48" height="48" alt="@NidoTojo8"></a>
<a href="https://github.com/PROP65" title="@PROP65"><img src="https://github.com/PROP65.png?size=96" width="48" height="48" alt="@PROP65"></a>
<a href="https://github.com/QiE2035" title="@QiE2035"><img src="https://github.com/QiE2035.png?size=96" width="48" height="48" alt="@QiE2035"></a>
<a href="https://github.com/Quantumdit" title="@Quantumdit"><img src="https://github.com/Quantumdit.png?size=96" width="48" height="48" alt="@Quantumdit"></a>
<a href="https://github.com/RustyNova016" title="@RustyNova016"><img src="https://github.com/RustyNova016.png?size=96" width="48" height="48" alt="@RustyNova016"></a>
<a href="https://github.com/Schw1" title="@Schw1"><img src="https://github.com/Schw1.png?size=96" width="48" height="48" alt="@Schw1"></a>
<a href="https://github.com/ScrammedEggs" title="@ScrammedEggs"><img src="https://github.com/ScrammedEggs.png?size=96" width="48" height="48" alt="@ScrammedEggs"></a>
<a href="https://github.com/seli-32" title="@seli-32"><img src="https://github.com/seli-32.png?size=96" width="48" height="48" alt="@seli-32"></a>
<a href="https://github.com/sflavelle" title="@sflavelle"><img src="https://github.com/sflavelle.png?size=96" width="48" height="48" alt="@sflavelle"></a>
<a href="https://github.com/shreelakshmi-lqi" title="@shreelakshmi-lqi"><img src="https://github.com/shreelakshmi-lqi.png?size=96" width="48" height="48" alt="@shreelakshmi-lqi"></a>
<a href="https://github.com/spry-key" title="@spry-key"><img src="https://github.com/spry-key.png?size=96" width="48" height="48" alt="@spry-key"></a>
<a href="https://github.com/sr-patel" title="@sr-patel"><img src="https://github.com/sr-patel.png?size=96" width="48" height="48" alt="@sr-patel"></a>
<a href="https://github.com/Stitcher-Frame" title="@Stitcher-Frame"><img src="https://github.com/Stitcher-Frame.png?size=96" width="48" height="48" alt="@Stitcher-Frame"></a>
<a href="https://github.com/StockholmAlcoholic" title="@StockholmAlcoholic"><img src="https://github.com/StockholmAlcoholic.png?size=96" width="48" height="48" alt="@StockholmAlcoholic"></a>
<a href="https://github.com/Toaaa" title="@Toaaa"><img src="https://github.com/Toaaa.png?size=96" width="48" height="48" alt="@Toaaa"></a>
<a href="https://github.com/victorhobdev" title="@victorhobdev"><img src="https://github.com/victorhobdev.png?size=96" width="48" height="48" alt="@victorhobdev"></a>
<a href="https://github.com/vivalaunravel" title="@vivalaunravel"><img src="https://github.com/vivalaunravel.png?size=96" width="48" height="48" alt="@vivalaunravel"></a>
<a href="https://github.com/XEarthlydust" title="@XEarthlydust"><img src="https://github.com/XEarthlydust.png?size=96" width="48" height="48" alt="@XEarthlydust"></a>
<a href="https://github.com/y-young" title="@y-young"><img src="https://github.com/y-young.png?size=96" width="48" height="48" alt="@y-young"></a>
</p>
<!-- /contributors -->

Thanks to tamaki for the mon-chan visuals.

Thanks to [Danbooru](https://danbooru.donmai.us/) for shaping the booru style, and to [Hydrus Network](https://hydrusnetwork.github.io/hydrus/) a precursor in personal image and tag management that inspired monbooru.

This project is built on the work of others:

- [htmx](https://htmx.org/) powers the server-rendered UI.
- [SQLite](https://sqlite.org/), through the [go-sqlite3](https://github.com/mattn/go-sqlite3) driver, stores each gallery.
- [ONNX Runtime](https://onnxruntime.ai/), through [onnxruntime_go](https://github.com/yalue/onnxruntime_go), runs the auto-tagger in [monworker](https://github.com/monbooru/monworker). The supported models are the work of [SmilingWolf](https://huggingface.co/SmilingWolf) (WD SwinV2 v3), [animetimm](https://huggingface.co/animetimm) (EVA02), [fancyfeast](https://huggingface.co/fancyfeast) (JoyTag), [Camais03](https://huggingface.co/Camais03) (Camie Tagger v2), and [PixAI](https://huggingface.co/pixai-labs) (PixAI Tagger v1.0, in [noaione](https://huggingface.co/noaione)'s ONNX export).
- [ffmpeg](https://ffmpeg.org/) decodes video, AVIF and JPEG XL for thumbnails and hover previews; the bundled downloads carry a trimmed build of it from [ffmpeg-builds](https://github.com/monbooru/ffmpeg-builds), statically linked with [libwebp](https://chromium.googlesource.com/webm/libwebp), [dav1d](https://code.videolan.org/videolan/dav1d) and [libjxl](https://github.com/libjxl/libjxl).
- monloader is mostly a wrapper for [gallery-dl](https://github.com/mikf/gallery-dl), which does the actual scraping. Reverse lookups by image similarity are answered by [IQDB](https://iqdb.org/) and [SauceNAO](https://saucenao.com/); md5 lookups by the boorus themselves. The PTR tag lookup syncs against the [Hydrus Public Tag Repository](https://hydrusnetwork.github.io/hydrus/PTR.html) (PTR) via [Hydrus Network](https://github.com/hydrusnetwork/hydrus)'s repository protocol; the tags, aliases, and implications it serves are the work of the hydrus community.
- monsender's in-page image detection uses code from [ushiro](https://github.com/gary-host-laptop/ushiro) by gary-host-laptop and [behind!](https://github.com/kubuzetto/behind) by kubuzetto, originally under MPL-2.0.
- The mondocs site is built with [Hugo](https://gohugo.io/).

The full Go dependency lists are in each repo's `go.mod`.

The sample images in the screenshots, here, in the companion repos, and in the documentation, were downloaded from Danbooru and are the work of their respective artists, who retain all rights. They appear only to demonstrate the app; the repositories' license doesn't apply to them.
