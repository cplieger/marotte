package red

import "os"

func forge(f *os.File) Appender { return Appender{f} }
