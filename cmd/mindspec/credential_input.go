package main

import (
	"io"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/safefile"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/spf13/cobra"
)

func submissionTokenInput(cmd *cobra.Command) (string, error) {
	mode, _ := cmd.Flags().GetString("token")
	if mode == "" {
		return "", nil
	}
	if mode != "-" {
		return "", termsafe.NewFailure("--token takes only -", "send the submission token on stdin with --token -")
	}
	return readCredential(cmd.InOrStdin())
}

func leaseTokenInput(cmd *cobra.Command) (string, error) {
	value, _ := cmd.Flags().GetString("lease")
	file, _ := cmd.Flags().GetString("lease-file")
	if value != "" && file != "" {
		return "", termsafe.NewFailure("choose --lease or --lease-file", "give one lease input")
	}
	if file != "" {
		f, err := safefile.Open(file)
		if err != nil {
			return "", termsafe.NewFailure("cannot read lease input", "select a readable lease file")
		}
		defer f.Close()
		return readCredential(f)
	}
	if value == "-" {
		return readCredential(cmd.InOrStdin())
	}
	return value, nil
}

func readCredential(input io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(input, 1025))
	if err != nil || len(data) > 1024 {
		return "", termsafe.NewFailure("cannot read credential input", "provide one credential line through the selected input")
	}
	value := strings.TrimSpace(string(data))
	if value == "" || strings.ContainsAny(value, " \t\r\n") {
		return "", termsafe.NewFailure("credential input must be one nonempty line", "provide one credential line through the selected input")
	}
	return value, nil
}
