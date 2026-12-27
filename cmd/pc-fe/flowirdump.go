package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"

	"github.com/panoptiorg/panoptife-go/internal/flowir"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// flowirDumpCmd prints Flow IR files as stable text or JSON, or counts their
// fact kinds.
func flowirDumpCmd() *cobra.Command {
	var asJSON, facts, sizes bool
	c := &cobra.Command{
		Use:   "flowir-dump <file-or-dir>...",
		Short: "Print Flow IR files (.pb) as text or JSON",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var files []string
			for _, a := range args {
				st, err := os.Stat(a)
				if err != nil {
					return err
				}
				if !st.IsDir() {
					files = append(files, a)
					continue
				}
				m, err := filepath.Glob(filepath.Join(a, "*.pb"))
				if err != nil {
					return err
				}
				files = append(files, m...)
			}
			sort.Strings(files)
			total := map[fpb.FactKind]int{}
			bytes := map[string]int{}
			for _, f := range files {
				blob, err := os.ReadFile(f)
				if err != nil {
					return err
				}
				p, err := flowir.Read(blob)
				if err != nil {
					return fmt.Errorf("%s: %w", f, err)
				}
				switch {
				case sizes:
					for k, n := range flowir.Sizes(p) {
						bytes[k] += n
					}
				case facts:
					for k, n := range flowir.Count(p) {
						total[k] += n
					}
				case asJSON:
					j, err := flowir.JSON(p)
					if err != nil {
						return err
					}
					fmt.Println(string(j))
				default:
					fmt.Print(flowir.Text(p))
				}
			}
			if facts {
				fmt.Print(flowir.CountText(total))
			}
			if sizes {
				var ks []string
				for k := range bytes {
					ks = append(ks, k)
				}
				sort.Strings(ks)
				for _, k := range ks {
					fmt.Printf("%s %d\n", k, bytes[k])
				}
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print JSON instead of text")
	c.Flags().BoolVar(&sizes, "sizes", false, "print the size in bytes of each part of the files, summed over the files")
	c.Flags().BoolVar(&facts, "facts", false, "print the number of occurrences of each fact kind, summed over the files")
	return c
}
