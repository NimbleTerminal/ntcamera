module nimbleterminal.dev/ntcamera

go 1.26.0

require (
	golang.org/x/sys v0.50.0
	nimbleterminal.dev/ntmediabox v0.2.0
)

require (
	nimbleterminal.dev/ntconfine v0.2.1-0.20261201184238-913c67d5c801 // indirect
	nimbleterminal.dev/ntconfine/pkg/confine v0.3.0 // indirect
	nimbleterminal.dev/ntmediabox/pkg/mediabox v0.2.0 // indirect
)

replace nimbleterminal.dev/ntconfine/pkg/confine v0.3.0 => nimbleterminal.dev/ntconfine/pkg/confine v0.2.1-0.20261201184238-913c67d5c801
