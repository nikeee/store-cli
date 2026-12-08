## store apple placements set

Show an image as header or search results image of one locale

### Synopsis

Makes the header (product page header, 3840x1646 PNG) or the search results image (3:2, 1920x1280 to
3840x2560) of one locale show an image of the asset library; a 5244x2950 PNG fits both. The image
is a file or --asset <id>. A file is checked locally, then found in the library by its MD5, or
uploaded (see assets upload; --timeout is the time for that). If the placement already shows that
image, nothing happens. Otherwise the old placement is deleted and a new one created (Apple cannot
change one); the old image stays in the library. The placement groups come from Apple's reference
data for the image's spec; an image that fits none is an error before anything changes. Apple accepts
changes only on an editable version. With --dry-run the result is the planned Plan.

Result: [CreativePlacement]

```
store apple placements set <header|search> --locale <l> (<png|jpeg> | --asset <id>) [--version <v>] [flags]
```

### Examples

```
  store apple placements set header --locale de-DE store/de-DE/header.png
  store apple placements set search --locale en-US --asset 6f0c2a4e-...
```

### Options

```
      --asset string       ID of an image in the asset library, instead of a file
      --dry-run            print what would change, change nothing
  -h, --help               help for set
      --locale string      locale, e.g. en-US (required)
      --timeout duration   how long an upload may take until Apple processed it, e.g. 90s, 10m, 1h (default 10m0s)
      --version string     app version (default: the editable version, else the live one)
```

### Options inherited from parent commands

```
      --app string        bundle ID of the app, e.g. com.example.app (default $APPLE_APPSTORE_BUNDLE_ID)
  -o, --output string     output format: text, json or toon (default: auto)
      --platform string   platform of versions, builds and screenshots: ios, macos, tvos or visionos (default "ios")
  -v, --verbose           log every HTTP request to stderr
```

### SEE ALSO

* [store apple placements](store_apple_placements.md)	 - Set the header and search results images of the product page

