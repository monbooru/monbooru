package item

import "database/sql"

func RequireAffected(res sql.Result, err, notFound error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return notFound
	}
	return nil
}
