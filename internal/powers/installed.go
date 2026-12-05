package powers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/cplieger/marotte/internal/jsonfault"
	"github.com/cplieger/marotte/internal/userjson"
)

const maxPowerFileBytes = 1 << 20

// legacyStripped are the members KAS's own legacy-Power render drops: the
// approval lists belong to the IDE's trust prompt, which KAS does not read.
var legacyStripped = []string{"autoApprove", "allowedTools"}

// legacyServers renders `powers.mcpServers` from the Powers installed under
// installedDir (`~/.kiro/powers/installed`): every server of every legacy Power,
// keyed `power-<power>-<server>` as KAS's resolver expects. An agent plugin
// (`dev.kiro/plugin.json`) is skipped, because KAS loads its servers itself. A
// Power whose mcp.json cannot be read, or a server key two Powers derive, is left
// out and reported as a *scanError, so one bad directory does not drop the others'.
func legacyServers(installedDir string) (map[string]json.RawMessage, []error) {
	out := map[string]json.RawMessage{}
	dirents, err := os.ReadDir(installedDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return out, []error{err}
	}
	var errs []error
	owners := map[string][]serverOwner{}
	for _, d := range dirents {
		name := d.Name()
		if !d.IsDir() || !ValidName(name) {
			continue
		}
		dir := filepath.Join(installedDir, name)
		if _, err := os.Lstat(filepath.Join(dir, "dev.kiro", "plugin.json")); err == nil {
			continue
		}
		servers, err := readServers(filepath.Join(dir, "mcp.json"))
		if err != nil {
			errs = append(errs, &scanError{Power: name, Err: err})
			continue
		}
		for _, server := range sortedNames(servers) {
			key := "power-" + name + "-" + server
			owners[key] = append(owners[key], serverOwner{power: name, position: servers[server].position})
			out[key] = servers[server].raw
		}
	}
	return out, append(errs, dropCollisions(out, owners)...)
}

// dropCollisions removes every key two Powers derive (`a-b`+`c` and `a`+`b-c` both
// give `power-a-b-c`), because keeping either would run one Power's server under
// the other's name; each such Power is reported as a *scanError naming its server by position.
func dropCollisions(out map[string]json.RawMessage, owners map[string][]serverOwner) []error {
	var errs []error
	for _, key := range sortedNames(owners) {
		claims := owners[key]
		if len(claims) < 2 {
			continue
		}
		delete(out, key)
		for _, c := range claims {
			errs = append(errs, &scanError{
				Power: c.power,
				Err:   fmt.Errorf("mcpServers entry %d derives the same server key as another power's", c.position),
			})
		}
	}
	return errs
}

type serverOwner struct {
	power    string
	position int
}

// powerServer is one mcpServers member as rendered, with its one-based position in the file's object.
type powerServer struct {
	raw      json.RawMessage
	position int
}

func readServers(path string) (map[string]powerServer, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("mcp.json is not a regular file")
	}
	if info.Size() > maxPowerFileBytes {
		return nil, fmt.Errorf("mcp.json is over %d bytes", maxPowerFileBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	body := userjson.Body(data)
	var doc struct {
		MCPServers map[string]map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, errors.New("mcp.json: " + jsonfault.Reason(err))
	}
	var order struct {
		MCPServers json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(body, &order); err != nil {
		return nil, errors.New("mcp.json: " + jsonfault.Reason(err))
	}
	positions := memberPositions(order.MCPServers)
	out := make(map[string]powerServer, len(doc.MCPServers))
	for server, entry := range doc.MCPServers {
		if server == "" || entry == nil {
			continue
		}
		for _, k := range legacyStripped {
			delete(entry, k)
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		out[server] = powerServer{raw: raw, position: positions[server]}
	}
	return out, nil
}

// memberPositions is each member name of the JSON object raw with its one-based position: the last for a repeated
// name, the one encoding/json keeps.
func memberPositions(raw json.RawMessage) map[string]int {
	positions := map[string]int{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return positions
	}
	for i := 1; dec.More(); i++ {
		tok, err := dec.Token()
		if err != nil {
			return positions
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return positions
		}
		if name, ok := tok.(string); ok {
			positions[name] = i
		}
	}
	return positions
}

func sortedNames[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
