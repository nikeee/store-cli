## store apple assets delete

Delete images from the asset library

### Synopsis

Deletes the images with these IDs (see assets list). An ID that does not exist is a skip. Apple deletes
only images that are on no placement (remove them with placements delete) and were never submitted.
With --dry-run the result is the planned Plan.

Result: [AssetDeleted]

```
store apple assets delete <asset-id>... [flags]
```

### Examples

```
  store apple assets delete 6f0c2a4e-...
```

### Options

```
      --dry-run   print what would change, change nothing
  -h, --help      help for delete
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

