package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/sandrolain/entitybase/internal/apiclient"
	"github.com/sandrolain/entitybase/internal/recordfile"
)

type recordsAPIClient struct{ client *apiclient.Client }

func newRecordsAPIClient(server string, token apiclient.TokenSource, transport http.RoundTripper) (*recordsAPIClient, error) {
	c, err := apiclient.New(server, token, transport)
	if err != nil {
		return nil, fmt.Errorf("--server: %w", err)
	}
	return &recordsAPIClient{client: c}, nil
}

type exportMetadata struct {
	Files   []json.RawMessage `json:"files"`
	Secrets []json.RawMessage `json:"secrets"`
	moving  bool              // records still changed during the last pass
}

type exportRecord struct {
	ID       string            `json:"id"`
	Data     map[string]any    `json:"data"`
	Warnings []json.RawMessage `json:"warnings"`
}

type exportChange struct {
	Op     string       `json:"op"`
	Key    string       `json:"key"`
	Record exportRecord `json:"record"`
}

type exportPage struct {
	Changes []exportChange `json:"changes"`
	Cursor  string         `json:"cursor"`
	More    bool           `json:"more"`
}

type savedExportRecord struct {
	id      string
	data    map[string]any
	invalid bool
}

func recordsExportCommand() *cobra.Command {
	f := recordsFlags{}
	cmd := &cobra.Command{Use: "export <entity>...", Short: "Export readable records", Args: cobra.MinimumNArgs(1)}
	bindRecordsFlags(cmd, &f)
	cmd.RunE = func(cmd *cobra.Command, entities []string) error {
		if err := validateRecordExportArgs(f.output, entities); err != nil {
			return err
		}
		client, err := f.client(cmd)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return exportRecords(ctx, cmd, client, f.output, entities)
	}
	return cmd
}

func (c *recordsAPIClient) metadata(ctx context.Context, entity string) (exportMetadata, error) {
	var result exportMetadata
	err := c.client.JSON(ctx, http.MethodGet, []string{"api", "v1", "entities", entity, "metadata"}, nil, &result,
		apiclient.RequestOptions{Accepted: []int{http.StatusOK}, Retry429: true})
	return result, err
}

func (c *recordsAPIClient) page(ctx context.Context, entity, since string) (exportPage, error) {
	q := url.Values{"limit": {"200"}}
	if since != "" {
		q.Set("since", since)
	}
	var result exportPage
	err := c.client.JSON(ctx, http.MethodGet, []string{"api", "v1", "entities", entity, "changes"}, nil, &result,
		apiclient.RequestOptions{Accepted: []int{http.StatusOK}, Query: q, Retry429: true})
	return result, err
}

const maxExportPasses = 10

// exportState is the copy of one entity built from its change feed.
type exportState struct {
	cursor  string
	order   []string // keys, in the order they first appeared
	seen    map[string]bool
	records map[string]savedExportRecord
}

func collectEntity(ctx context.Context, c *recordsAPIClient, entity string) (exportMetadata, []savedExportRecord, error) {
	for restarted := false; ; restarted = true {
		meta, err := c.metadata(ctx, entity)
		if err != nil {
			return exportMetadata{}, nil, err
		}
		state := exportState{seen: map[string]bool{}, records: map[string]savedExportRecord{}}
		// Each answer shows the entity at one moment, so the copy is consistent
		// when one answer holds all the changes since the previous pass.
		meta.moving = true
		for pass := 0; pass < maxExportPasses && meta.moving; pass++ {
			var pages int
			if pages, err = c.readChanges(ctx, entity, &state); err != nil {
				break
			}
			meta.moving = pages > 1
		}
		if isGone(err) && !restarted {
			continue
		}
		if isGone(err) {
			return exportMetadata{}, nil, errors.New("definitions or permissions keep changing: try again later")
		}
		if err != nil {
			return exportMetadata{}, nil, err
		}
		records := make([]savedExportRecord, 0, len(state.records))
		for _, key := range state.order {
			if record, ok := state.records[key]; ok {
				records = append(records, record)
			}
		}
		return meta, records, nil
	}
}

// readChanges applies the pages from the cursor to the last one, and counts them.
func (c *recordsAPIClient) readChanges(ctx context.Context, entity string, state *exportState) (int, error) {
	for pages := 1; ; pages++ {
		page, err := c.page(ctx, entity, state.cursor)
		if err != nil {
			return pages, err
		}
		if page.Cursor == "" || page.More && page.Cursor == state.cursor {
			return pages, errors.New("changes cursor did not advance")
		}
		for _, change := range page.Changes {
			switch {
			case change.Key == "":
				return pages, errors.New("changes response has an empty key")
			case change.Op == "remove":
				delete(state.records, change.Key)
			case change.Op != "upsert":
				return pages, errors.New("invalid operation in changes response")
			case change.Record.Data == nil || change.Record.ID == "":
				return pages, errors.New("invalid record data in changes response")
			default:
				if !state.seen[change.Key] {
					state.seen[change.Key] = true
					state.order = append(state.order, change.Key)
				}
				state.records[change.Key] = savedExportRecord{change.Record.ID, change.Record.Data, len(change.Record.Warnings) > 0}
			}
		}
		state.cursor = page.Cursor
		if !page.More {
			return pages, nil
		}
	}
}

func isGone(err error) bool {
	var httpErr *apiclient.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusGone
}

func exportRecords(ctx context.Context, cmd *cobra.Command, client *recordsAPIClient, output string, entities []string) error {
	temp, err := os.CreateTemp(filepath.Dir(output), ".entitybase-records-*") // mode 0600
	if err != nil {
		return fmt.Errorf("create temporary output: %w", err)
	}
	defer func() {
		_ = temp.Close()
		_ = os.Remove(temp.Name())
	}()
	buffer := bufio.NewWriter(temp)
	w := recordfile.NewWriter(buffer)
	if err := w.Header(); err != nil {
		return fmt.Errorf("write export: %w", err)
	}
	for _, entity := range entities {
		if err := exportEntity(ctx, cmd.ErrOrStderr(), client, w, entity); err != nil {
			return fmt.Errorf("entity %s: %w", entity, err)
		}
	}
	if err := buffer.Flush(); err != nil {
		return fmt.Errorf("write export: %w", err)
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("sync export: %w", err)
	}
	// Unlike a rename, a link never replaces a file created in the meantime.
	if err := os.Link(temp.Name(), output); err != nil {
		return fmt.Errorf("publish export: %w", err)
	}
	return nil
}

func exportEntity(ctx context.Context, messages io.Writer, client *recordsAPIClient, w *recordfile.Writer, entity string) error {
	meta, records, err := collectEntity(ctx, client, entity)
	if err != nil {
		return err
	}
	invalid := 0
	for _, record := range records {
		if err := w.Write(recordfile.Record{Entity: entity, ID: record.id, Data: record.data}); err != nil {
			return fmt.Errorf("write export: %w", err)
		}
		if record.invalid {
			invalid++
		}
	}
	_, _ = fmt.Fprintf(messages, "%s: %d records written\n", entity, len(records))
	if meta.moving {
		_, _ = fmt.Fprintf(messages, "%s: warning: records kept changing during the export, so the file can mix different moments\n", entity)
	}
	if len(meta.Files) > 0 {
		_, _ = fmt.Fprintf(messages, "%s: warning: files are not included\n", entity)
	}
	if len(meta.Secrets) > 0 {
		_, _ = fmt.Fprintf(messages, "%s: warning: secrets are not included\n", entity)
	}
	if invalid > 0 {
		_, _ = fmt.Fprintf(messages, "%s: warning: %d records do not match the current schema\n", entity, invalid)
	}
	return nil
}
