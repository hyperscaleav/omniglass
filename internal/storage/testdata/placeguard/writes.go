// Package placeguard is what TestThePlaceGuardFindsAWriteThatDoesNotAsk reads:
// writes that change a place, some with no watch around them.
package placeguard

func exec(string) {}

type watch struct{}

func (watch) gained() {}

func watchPlaces() watch { return watch{} }

func asked() {
	w := watchPlaces()
	exec(`update system set parent_id = $2 where id = $1`)
	w.gained()
}

func reads() {
	exec(`update component set label = $1 where location_id = $2`)
	exec(`select 1 from membership_relationship`)
}

func unasked() { exec(`update component c set name = $3, location_id = $2 where c.id = $1`) }

func outside() {
	w := watchPlaces()
	w.gained()
	exec(`update location set parent_id = $2 where id = $1`)
}

func spliced(table string) { exec(`update ` + table + ` set parent_id = $2 where id = $1`) }

func joins() { exec(`insert into membership_relationship (downstream_system_id) values ($1)`) }

func helper() { exec(`delete from membership_relationship where id = $1`) }

func callsHelper() { helper() }

func watchesHelper() {
	w := watchPlaces()
	helper()
	w.gained()
}

func (watch) joining() {}

func (watch) refuseGains() {}

func makes(w watch) {
	w.joining()
	exec(`insert into membership_relationship (downstream_system_id) values ($1)`)
}

func makesUnasked() { makes(watch{}) }

func makesAsked() {
	var w watch
	makes(w)
	w.refuseGains()
}
