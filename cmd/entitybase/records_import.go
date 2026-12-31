package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/sandrolain/entitybase/internal/apiclient"
	"github.com/sandrolain/entitybase/internal/recordfile"
	"github.com/sandrolain/entitybase/internal/registry"
)

const defaultImportMaxSize int64 = 256 << 20
const importBatchRecords = 100
const importBatchBytes = 1 << 20
const importBatchReferences = 1000 // limit of the server

type importMetadata struct {
	Schema    json.RawMessage `json:"schema"`
	Relations []struct {
		Field  string `json:"field"`
		Entity string `json:"entity"`
		Kind   string `json:"kind"`
	} `json:"relations"`
	Assigned   []string `json:"assigned"`
	Operations []string `json:"operations"`
}

type importOperation struct {
	Op     string         `json:"op"`
	Entity string         `json:"entity"`
	ID     string         `json:"id"`
	Data   map[string]any `json:"data"`
}

type importResult struct {
	Results []struct {
		Status int `json:"status"`
	} `json:"results"`
}

type importSummary struct{ created, present, skipped, unsent int }

func recordsImportCommand() *cobra.Command {
	f := recordsFlags{}
	var maxSize int64
	var assignIDs, onExisting string
	var check bool
	cmd := &cobra.Command{Use: "import <file>", Short: "Import records", Args: cobra.ExactArgs(1)}
	cmd.Flags().StringVar(&f.server, "server", "http://127.0.0.1:8080", "server URL")
	cmd.Flags().Int64Var(&maxSize, "max-size", defaultImportMaxSize, "maximum input file size in bytes")
	cmd.Flags().StringVar(&assignIDs, "assign-ids", "", "write a copy with IDs to this new file")
	cmd.Flags().StringVar(&onExisting, "on-existing", "fail", "behavior for existing IDs: fail or skip")
	cmd.Flags().BoolVar(&check, "check", false, "validate without writing")
	bindConnectionFlags(cmd, &f.connection)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if maxSize < 1 {
			return errors.New("--max-size must be positive")
		}
		if onExisting != "fail" && onExisting != "skip" {
			return errors.New("--on-existing must be fail or skip")
		}
		client, err := f.client(cmd)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		// A second signal ends the command at once.
		context.AfterFunc(ctx, stop)
		return importRecords(ctx, cmd, client, args[0], maxSize, assignIDs, onExisting, check)
	}
	return cmd
}

func (c *recordsAPIClient) importMetadata(ctx context.Context, entity string) (importMetadata, error) {
	var result importMetadata
	err := c.client.JSON(ctx, http.MethodGet, []string{"api", "v1", "entities", entity, "metadata"}, nil, &result,
		apiclient.RequestOptions{Accepted: []int{http.StatusOK}, Retry429: true})
	return result, err
}

func (c *recordsAPIClient) batch(ctx context.Context, ops []importOperation) (importResult, error) {
	var result importResult
	// An interrupted request would leave the outcome of the group unknown.
	err := c.client.JSON(context.WithoutCancel(ctx), http.MethodPost, []string{"api", "v1", "batch"}, map[string]any{"operations": ops}, &result,
		apiclient.RequestOptions{Accepted: []int{http.StatusOK}, Retry429: true})
	return result, err
}

func (c *recordsAPIClient) exists(ctx context.Context, rec recordfile.Record) (bool, error) {
	err := c.client.JSON(ctx, http.MethodGet, []string{"api", "v1", "entities", rec.Entity, rec.ID}, nil, nil,
		apiclient.RequestOptions{Accepted: []int{http.StatusOK}, Retry429: true})
	if err == nil {
		return true, nil
	}
	var httpErr *apiclient.HTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
		return false, nil
	}
	return false, err
}

func importRecords(ctx context.Context, cmd *cobra.Command, client *recordsAPIClient, path string, maxSize int64, assignIDs, onExisting string, check bool) error {
	records, err := readImportFile(path, maxSize)
	if err != nil {
		return err
	}
	withoutID := 0
	for i := range records {
		if records[i].ID == "" {
			withoutID++
			if assignIDs == "" {
				return fmt.Errorf("line %d, entity %s: missing id; use --assign-ids <new file>", records[i].Line, records[i].Entity)
			}
			id, e := uuid.NewV7()
			if e != nil {
				return e
			}
			records[i].ID = id.String()
		}
	}
	metas := make(map[string]importMetadata)
	for _, rec := range records {
		if _, ok := metas[rec.Entity]; ok {
			continue
		}
		meta, e := client.importMetadata(ctx, rec.Entity)
		if e != nil {
			return fmt.Errorf("entity %s metadata: %w", rec.Entity, e)
		}
		if !slices.Contains(meta.Operations, "create") {
			return fmt.Errorf("entity %s: create is not allowed", rec.Entity)
		}
		metas[rec.Entity] = meta
	}
	relations := map[string][]recordfile.Relation{}
	for entity, meta := range metas {
		for _, rel := range meta.Relations {
			if rel.Entity != "" {
				relations[entity] = append(relations[entity], recordfile.Relation{Field: rel.Field, TargetEntity: rel.Entity, Many: rel.Kind == "many"})
			}
		}
	}
	order, err := recordfile.Order(records, relations)
	if err != nil {
		var dup *recordfile.DuplicateIDError
		if errors.As(err, &dup) {
			return fmt.Errorf("duplicate ID: entity %s, ID %s, lines %d and %d", dup.Entity, dup.ID, dup.FirstLine, dup.SecondLine)
		}
		var cycle *recordfile.CycleError
		if errors.As(err, &cycle) {
			for i, circle := range cycle.Cycles {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "circle %d:\n", i+1)
				for _, ref := range circle {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "  entity %s, ID %s, line %d\n", ref.Entity, ref.ID, ref.Line)
				}
			}
		}
		return err
	}
	if withoutID > 0 && !check {
		if err := writeAssignedCopy(assignIDs, records); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%d IDs assigned in %s: use that file to repeat the import\n", withoutID, assignIDs)
	}
	removeAssigned(cmd.ErrOrStderr(), records, metas)
	if check {
		return checkImport(cmd, records, metas)
	}
	ordered := make([]recordfile.Record, len(order))
	for i, index := range order {
		ordered[i] = records[index]
	}
	return sendImport(ctx, cmd, client, ordered, relations, onExisting)
}

func readImportFile(path string, maxSize int64) ([]recordfile.Record, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read input: %w", err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("read input: %w", err)
	}
	if info.Size() > maxSize {
		return nil, fmt.Errorf("input file exceeds --max-size (%d bytes)", maxSize)
	}
	r := recordfile.NewReader(io.LimitReader(file, maxSize), int(maxSize))
	var records []recordfile.Record
	for {
		rec, err := r.Next()
		if err == io.EOF {
			return records, nil
		}
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
}

// removeAssigned drops the fields that the server refuses in a create request.
func removeAssigned(messages io.Writer, records []recordfile.Record, metas map[string]importMetadata) {
	removed := map[[2]string]int{}
	for _, rec := range records {
		for _, field := range metas[rec.Entity].Assigned {
			if deleteImportPath(rec.Data, field) {
				removed[[2]string{rec.Entity, field}]++
			}
		}
	}
	keys := slices.SortedFunc(maps.Keys(removed), func(a, b [2]string) int { return slices.Compare(a[:], b[:]) })
	for _, key := range keys {
		_, _ = fmt.Fprintf(messages, "%s: field %s is set by the server, removed from %d records\n", key[0], key[1], removed[key])
	}
}

const maxCheckMessages = 20

func checkImport(cmd *cobra.Command, records []recordfile.Record, metas map[string]importMetadata) error {
	entities := map[string]*registry.Entity{}
	for name, meta := range metas {
		definition, err := json.Marshal(map[string]any{"name": name, "schema": meta.Schema})
		if err != nil {
			return err
		}
		if entities[name], err = registry.Parse(definition); err != nil {
			return fmt.Errorf("entity %s schema: %w", name, err)
		}
	}
	invalid, warnings, printed := 0, 0, 0
	for _, rec := range records {
		wrong, missing := []string{}, []string{}
		for _, violation := range entities[rec.Entity].Validate(rec.Data) {
			if violation.Message != "missing required property" {
				wrong = append(wrong, violation.Path)
			} else if !assignedPath(metas[rec.Entity].Assigned, violation.Path) {
				missing = append(missing, violation.Path)
			}
		}
		if len(wrong) > 0 {
			invalid++
		} else if len(missing) > 0 {
			warnings++
		}
		// Only the paths: a message can repeat the value.
		for _, problem := range []struct {
			text  string
			paths []string
		}{{"invalid", wrong}, {"warning: missing, and needed unless the definition has a default,", missing}} {
			if len(problem.paths) > 0 && printed < maxCheckMessages {
				printed++
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "line %d, entity %s, ID %s: %s %s\n", rec.Line, rec.Entity, rec.ID, problem.text, strings.Join(problem.paths, ", "))
			}
		}
	}
	if printed == maxCheckMessages {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "more records may have problems: only the first ones are listed")
	}
	if invalid > 0 {
		return fmt.Errorf("%d of %d records do not match the schema", invalid, len(records))
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%d records checked, %d with warnings. Server rules and references to records outside the file are not checked.\n", len(records), warnings)
	return nil
}

// assignedPath tells whether the server fills a missing path, or a value in it.
func assignedPath(assigned []string, pointer string) bool {
	for _, field := range assigned {
		path := "/" + strings.ReplaceAll(field, ".", "/")
		if path == pointer || strings.HasPrefix(path, pointer+"/") {
			return true
		}
	}
	return false
}

// deleteImportPath keeps an object left empty: without it, the server could add
// the default of the whole object.
func deleteImportPath(current map[string]any, path string) bool {
	parts := strings.Split(path, ".")
	for _, part := range parts[:len(parts)-1] {
		child, ok := current[part].(map[string]any)
		if !ok {
			return false
		}
		current = child
	}
	last := parts[len(parts)-1]
	_, found := current[last]
	delete(current, last)
	return found
}

func writeAssignedCopy(path string, records []recordfile.Record) error {
	temp, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create ID copy: %w", err)
	}
	ok := false
	defer func() {
		_ = temp.Close()
		if !ok {
			_ = os.Remove(path)
		}
	}()
	buffer := bufio.NewWriter(temp)
	w := recordfile.NewWriter(buffer)
	if err = w.Header(); err != nil {
		return err
	}
	for _, rec := range records {
		if err = w.Write(rec); err != nil {
			return err
		}
	}
	if err = buffer.Flush(); err != nil {
		return err
	}
	if err = temp.Sync(); err != nil {
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	ok = true
	return nil
}

func sendImport(ctx context.Context, cmd *cobra.Command, client *recordsAPIClient, records []recordfile.Record, relations map[string][]recordfile.Relation, onExisting string) error {
	summary := importSummary{unsent: len(records)}
	defer func() {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "created %d, already present %d, skipped %d, not sent %d\n", summary.created, summary.present, summary.skipped, summary.unsent)
	}()
	for len(records) > 0 {
		size, references, end := 0, 0, 0
		for end < len(records) && end < importBatchRecords {
			raw, err := json.Marshal(records[end].Data)
			if err != nil {
				return err
			}
			size += len(raw)
			references += countReferences(records[end], relations)
			if end > 0 && (size > importBatchBytes || references > importBatchReferences) {
				break
			}
			end++
		}
		if err := sendImportGroup(ctx, cmd, client, slices.Clone(records[:end]), onExisting, &summary); err != nil {
			return err
		}
		records = records[end:]
		if ctx.Err() != nil && len(records) > 0 {
			return errors.New("interrupted: repeat the same command to continue")
		}
	}
	return nil
}

func countReferences(rec recordfile.Record, relations map[string][]recordfile.Relation) int {
	count := 0
	for _, relation := range relations[rec.Entity] {
		switch value := rec.Data[relation.Field].(type) {
		case string:
			count++
		case []any:
			count += len(value)
		}
	}
	return count
}

// sendImportGroup saves the records together, without those that it may skip.
func sendImportGroup(ctx context.Context, cmd *cobra.Command, client *recordsAPIClient, group []recordfile.Record, onExisting string, summary *importSummary) error {
	for len(group) > 0 {
		ops := make([]importOperation, len(group))
		for i, rec := range group {
			ops[i] = importOperation{Op: "create", Entity: rec.Entity, ID: rec.ID, Data: rec.Data}
		}
		result, err := client.batch(ctx, ops)
		if err == nil {
			if len(result.Results) != len(group) {
				return errors.New("invalid batch result count")
			}
			for _, res := range result.Results {
				if res.Status == http.StatusCreated {
					summary.created++
				} else {
					summary.present++
				}
			}
			summary.unsent -= len(group)
			return nil
		}
		var refused *apiclient.HTTPError
		if !errors.As(err, &refused) {
			return fmt.Errorf("the last group may have been saved, repeat the same command to continue: %w", err)
		}
		index, ok := numericIndex(refused.Index)
		if !ok || index < 0 || index >= len(group) {
			return err
		}
		rec := group[index]
		if onExisting == "skip" && refused.StatusCode == http.StatusConflict {
			found, err := client.exists(context.WithoutCancel(ctx), rec)
			if err != nil {
				return fmt.Errorf("line %d, entity %s, ID %s: %w", rec.Line, rec.Entity, rec.ID, err)
			}
			if found {
				summary.skipped++
				summary.unsent--
				group = slices.Delete(group, index, index+1)
				continue
			}
		}
		message := fmt.Sprintf("line %d, entity %s, ID %s", rec.Line, rec.Entity, rec.ID)
		if paths := validationPaths(refused.Errors); len(paths) > 0 {
			message += ", fields " + strings.Join(paths, ", ")
		}
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "after correcting the problem, repeat the same command: records already created are recognised")
		return fmt.Errorf("%s: %w", message, err)
	}
	return nil
}

func numericIndex(v any) (int, bool) {
	switch x := v.(type) {
	case json.Number:
		n, err := strconv.Atoi(string(x))
		return n, err == nil
	case float64:
		return int(x), x == float64(int(x))
	case int:
		return x, true
	}
	return 0, false
}

func validationPaths(value any) []string {
	var paths []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, child := range x {
				if k == "path" || k == "field" || k == "instance" || k == "instance_path" {
					if s, ok := child.(string); ok {
						paths = append(paths, s)
					}
				}
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(value)
	sort.Strings(paths)
	return paths
}
