## store apple assets list

List the creative images of the asset library

### Synopsis

Lists the creative images (header, search results, in-app events) of the app's asset library. Screenshots
and previews in the library are left out (see screenshots list). checksum is the MD5 store put into the
file name on upload, empty for images uploaded another way.

Result: [LibraryAsset]

```
store apple assets list [flags]
```

### Examples

```
  store apple assets list
```

### Options

```
  -h, --help   help for list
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

