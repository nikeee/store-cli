## store apple placements list

List the header and search results images of a version

### Synopsis

Lists per locale which asset library image the product page header and the search results show.
Without --version: the editable version if there is one, else the live one.

Result: [CreativePlacement]

```
store apple placements list [--locale <l>] [--version <v>] [flags]
```

### Examples

```
  store apple placements list --locale de-DE
```

### Options

```
  -h, --help             help for list
      --locale string    only this locale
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

