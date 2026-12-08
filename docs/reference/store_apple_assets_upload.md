## store apple assets upload

Upload images to the asset library

### Synopsis

Uploads each file as a creative image to the app's asset library, unless an image with the same content
is there already: the file is stored as <name>-<md5>.<ext>, and a file whose MD5 the library has is
skipped, so running it again uploads nothing. Files are PNG or JPEG without an alpha channel, checked
locally before any API call. Each upload is reserved, uploaded, committed and polled until Apple
processed it; --timeout is the time per file. Apple decides from the pixel size which placements an
image fits. With --dry-run the result is the planned Plan.

Result: [LibraryAsset]

```
store apple assets upload <png|jpeg>... [--timeout <d>] [flags]
```

### Examples

```
  store apple assets upload header.png search.png
```

### Options

```
      --dry-run            print what would change, change nothing
  -h, --help               help for upload
      --timeout duration   how long one file may take until Apple processed it, e.g. 90s, 10m, 1h (default 10m0s)
```

### Options inherited from parent commands

```
      --app string        bundle ID of the app, e.g. com.example.app (default $APPLE_APPSTORE_BUNDLE_ID)
  -o, --output string     output format: text, json or toon (default: auto)
      --platform string   platform of versions, builds and screenshots: ios, macos, tvos or visionos (default "ios")
  -v, --verbose           log every HTTP request to stderr
```

### SEE ALSO

* [store apple assets](store_apple_assets.md)	 - List, upload and delete images of the asset library

