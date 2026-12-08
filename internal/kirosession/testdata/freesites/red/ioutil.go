package red

import "io/ioutil"

func list(p string) error { _, err := ioutil.ReadDir(p); return err }
