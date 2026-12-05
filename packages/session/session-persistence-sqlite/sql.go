// Port of DSH packages/session/session-persistence-sqlite/src/sql.ts.
//
// The SQL text of this package, kept verbatim as DSH's files under
// resources/sql/ and embedded into the binary.

package sessionpersistencesqlite

import (
	"embed"
	"fmt"
)

//go:embed resources/sql
var sqlFS embed.FS

// SqlFile names one file under resources/sql/ without the `.sql` extension.
type SqlFile = string

// SqlFiles reads SQL files; the embedded texts never change.
type SqlFiles struct{}

// Text returns the whole text of one SQL file, including its leading comment.
func (SqlFiles) Text(name SqlFile) string {
	data, err := sqlFS.ReadFile("resources/sql/" + name + ".sql")
	if err != nil {
		panic(fmt.Sprintf(`SQL file "resources/sql/%s.sql" of the SQLite Session persistence package cannot be read`, name))
	}
	return string(data)
}
