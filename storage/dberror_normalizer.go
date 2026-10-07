//go:build linux || darwin

package storage

import (
	"github.com/go-sql-driver/mysql"
	sqlite "github.com/mattn/go-sqlite3"
)

const sqliteForeignKeyFailedMsg = "FOREIGN KEY constraint failed"

func normalizeDBError(mysqlDriverErr error, mappedError map[uint16]error) (err error) {
	err = mysqlDriverErr
	if mysqlErr, ok := err.(*mysql.MySQLError); ok {
		err = lookup(mysqlErr.Number, mappedError, mysqlErr)
	} else if sqliteErr, ok := err.(sqlite.Error); ok {
		// go-sqlite3 returns sqlite3.Error by value; unique/primary key violations map to MySQL's duplicate key (1062) and
		// foreign key violations to MySQL's row-is-referenced (1451). SQLite implements ON DELETE RESTRICT as an internal
		// RAISE trigger, so a referenced-parent DELETE fails with SQLITE_CONSTRAINT_TRIGGER, not _FOREIGNKEY.
		switch {
		case sqliteErr.ExtendedCode == sqlite.ErrConstraintUnique || sqliteErr.ExtendedCode == sqlite.ErrConstraintPrimaryKey:
			err = lookup(1062, mappedError, sqliteErr)
		case isSQLiteForeignKeyViolation(sqliteErr):
			err = lookup(1451, mappedError, sqliteErr)
		}
	} else if sqliteErr, ok := err.(*sqlite.ErrNoExtended); ok {
		switch *sqliteErr {
		case sqlite.ErrConstraintUnique:
			err = lookup(1062, mappedError, sqliteErr)
		}

	} else if sqliteErr, ok := err.(*sqlite.ErrNo); ok {
		switch *sqliteErr {
		case sqlite.ErrConstraint:
			err = lookup(1062, mappedError, sqliteErr)
		}
	}
	return err
}

func isSQLiteForeignKeyViolation(sqliteErr sqlite.Error) bool {
	return sqliteErr.ExtendedCode == sqlite.ErrConstraintForeignKey ||
		(sqliteErr.ExtendedCode == sqlite.ErrConstraintTrigger && sqliteErr.Error() == sqliteForeignKeyFailedMsg)
}

func lookup(number uint16, mappedError map[uint16]error, defaultErr error) (err error) {
	err = defaultErr
	if mappedErr, ok := mappedError[number]; ok {
		err = mappedErr
	}
	return err
}
