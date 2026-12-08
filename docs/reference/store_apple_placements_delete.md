## store apple placements delete

Remove the header or search results image of one locale

### Synopsis

Deletes the placement; the image stays in the asset library. No placement is a skip (exit 0). With
--dry-run the result is the planned Plan.

Result: PlacementsDeleted

```
store apple placements delete <header|search> --locale <l> [--version <v>] [flags]
```

### Examples

```
  store apple placements delete search --locale en-US
```

### Options

```
      --dry-run          print what would change, change nothing
  -h, --help             help for delete
      --locale string    locale, e.g. en-US (required)
      --version string   app version (default: the editable version, else the live one)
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

