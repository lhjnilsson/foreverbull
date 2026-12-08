package command

import pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"

// AlgorithmLimit is algorithmLimit for tests in this package.
func AlgorithmLimit(image string, algo *pb.Algorithm) (string, error) {
	return algorithmLimit(image, algo)
}

const (
	AlgorithmMaxFunctions      = algorithmMaxFunctions
	AlgorithmMaxParameters     = algorithmMaxParameters
	AlgorithmMaxNameRunes      = algorithmMaxNameRunes
	AlgorithmMaxKeyRunes       = algorithmMaxKeyRunes
	AlgorithmMaxTypeRunes      = algorithmMaxTypeRunes
	AlgorithmMaxDefaultRunes   = algorithmMaxDefaultRunes
	AlgorithmMaxNamespaces     = algorithmMaxNamespaces
	AlgorithmMaxNamespaceRunes = algorithmMaxNamespaceRunes
	AlgorithmMaxPathRunes      = algorithmMaxPathRunes
	AlgorithmMaxBytes          = algorithmMaxBytes
)
