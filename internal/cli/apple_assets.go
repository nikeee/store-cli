package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/nikeee/store-cli/internal/apple"
	"github.com/nikeee/store-cli/internal/clierr"
)

func newAppleAssetsCmd(Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "assets",
		Short: "List, upload and delete images of the asset library",
	}
	makeGroup(cmd)
	cmd.AddCommand(newAppleAssetsListCmd(), newAppleAssetsUploadCmd(), newAppleAssetsDeleteCmd())
	return cmd
}

func newAppleAssetsListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the creative images of the asset library",
		Long: "Lists the creative images (header, search results, in-app events) of the app's asset library. Screenshots\n" +
			"and previews in the library are left out (see screenshots list). checksum is the MD5 store put into the\n" +
			"file name on upload, empty for images uploaded another way.\n" +
			"Result: [LibraryAsset]",
		Example: "  store apple assets list",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, app, err := appleService(cmd)
			if err != nil {
				return err
			}
			assets, err := svc.ListAssets(cmd.Context(), app)
			if err != nil {
				return err
			}
			return emit(cmd, assets)
		},
	}
}

func newAppleAssetsUploadCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "upload <png|jpeg>... [--timeout <d>]",
		Short: "Upload images to the asset library",
		Long: "Uploads each file as a creative image to the app's asset library, unless an image with the same content\n" +
			"is there already: the file is stored as <name>-<md5>.<ext>, and a file whose MD5 the library has is\n" +
			"skipped, so running it again uploads nothing. Files are PNG or JPEG without an alpha channel, checked\n" +
			"locally before any API call. Each upload is reserved, uploaded, committed and polled until Apple\n" +
			"processed it; --timeout is the time per file. Apple decides from the pixel size which placements an\n" +
			"image fits. With --dry-run the result is the planned Plan.\n" +
			"Result: [LibraryAsset]",
		Example: "  store apple assets upload header.png search.png",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			timeout, _ := cmd.Flags().GetDuration("timeout")
			if timeout <= 0 {
				return clierr.Usagef("invalid --timeout %s (must be positive)", timeout)
			}
			if err := apple.CheckAssetFiles(args); err != nil {
				return err
			}
			svc, app, err := appleService(cmd)
			if err != nil {
				return err
			}
			dry := dryRun(cmd)
			assets, plan, err := svc.UploadAssets(cmd.Context(), app, args, timeout, dry)
			if err != nil {
				return err
			}
			if dry {
				return emit(cmd, plan)
			}
			return emit(cmd, assets)
		},
	}
	cmd.Flags().Duration("timeout", 10*time.Minute, "how long one file may take until Apple processed it, e.g. 90s, 10m, 1h")
	addDryRun(cmd)
	return cmd
}

func newAppleAssetsDeleteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <asset-id>...",
		Short: "Delete images from the asset library",
		Long: "Deletes the images with these IDs (see assets list). An ID that does not exist is a skip. Apple deletes\n" +
			"only images that are on no placement (remove them with placements delete) and were never submitted.\n" +
			"With --dry-run the result is the planned Plan.\n" +
			"Result: [AssetDeleted]",
		Example: "  store apple assets delete 6f0c2a4e-...",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, _, err := appleService(cmd)
			if err != nil {
				return err
			}
			dry := dryRun(cmd)
			res, plan, err := svc.DeleteAssets(cmd.Context(), args, dry)
			if err != nil {
				return err
			}
			if dry {
				return emit(cmd, plan)
			}
			return emit(cmd, res)
		},
	}
	addDryRun(cmd)
	return cmd
}
