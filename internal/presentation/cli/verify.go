package cli

import (
	"encoding/json"
	"fmt"

	"compressor/internal/extract"
	"compressor/internal/stats"
	"compressor/internal/ui"
	"github.com/spf13/cobra"
)

func (a *App) newVerifyCmd() *cobra.Command {
	var jsonOutput bool

	cmd := &cobra.Command{
		Use:     "verify <archive.zip>",
		Aliases: []string{"check", "test"},
		Short:   "Verify archive integrity, CRC32 checksums, path safety, and SHA256 digest",
		Long:    `Streams every entry of a .zip archive to verify CRC32 checksums, path traversal safety, and decompression-bomb limits without extracting to disk, and prints the archive SHA256 digest.`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			archivePath := args[0]

			engine := extract.New()
			res, err := engine.VerifyArchive(archivePath)
			if err != nil {
				return err
			}

			if jsonOutput {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}

			fmt.Println()
			ui.PrintSuccess(fmt.Sprintf("Archive integrity verified: %s", ui.PrettyPath(res.ArchivePath)))
			fmt.Println()
			fmt.Printf("   %-16s %s\n", ui.Dim("SHA256"), res.SHA256)
			fmt.Printf("   %-16s %s\n", ui.Dim("Archive Size"), stats.FormatBytes(res.ArchiveSizeBytes))
			fmt.Printf("   %-16s %s\n", ui.Dim("Uncompressed"), stats.FormatBytes(res.UncompressedBytes))
			fmt.Printf("   %-16s %d files, %d folders\n", ui.Dim("Entries"), res.TotalFiles, res.TotalDirs)
			fmt.Printf("   %-16s %dms\n", ui.Dim("Duration"), res.Duration.Milliseconds())
			fmt.Println()
			return nil
		},
	}

	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output verification result as JSON")
	return cmd
}
