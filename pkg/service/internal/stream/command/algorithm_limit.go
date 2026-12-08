package command

import (
	"unicode/utf8"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
)

const (
	// algorithmKilobyte is the divisor for the size sentence. The sentence
	// rounds the stored encoding up to a whole KB.
	algorithmKilobyte = 1024

	// Register caps for the algorithm stored after a check. Lengths are
	// characters (runes), not bytes. Counts are how many items the image
	// sent. These sit above the algorithms in the examples and tests.
	algorithmMaxFunctions      = 256
	algorithmMaxParameters     = 256
	algorithmMaxNameRunes      = 256
	algorithmMaxKeyRunes       = 256
	algorithmMaxTypeRunes      = 256
	algorithmMaxDefaultRunes   = 4096
	algorithmMaxNamespaces     = 256
	algorithmMaxNamespaceRunes = 256
	algorithmMaxPathRunes      = 4096
	// algorithmMaxBytes is 256 KB of repository.AlgorithmJSON, the bytes
	// SetAlgorithm stores. AlgorithmTooLarge says "256 KB", which is this
	// value. 262144 is allowed. 262145 is not.
	algorithmMaxBytes = 256 * algorithmKilobyte
)

// algorithmLimit reports the first limit algo breaks, or "" when it fits.
// The order is fixed so the sentence does not depend on which later limits
// would also fail:
//  1. function count
//  2. for each function, in slice order: name length, parameter count,
//     then for each parameter, in slice order: key length, type length,
//     default length
//  3. namespace count
//  4. namespace name length, in slice order
//  5. file path length
//  6. encoded size (AlgorithmJSON bytes)
//
// The parameter count is the list the worker sent. Asset, Assets, and
// Portfolio arguments are not in that list. An error is an encoding
// failure, which is not one of these limits.
func algorithmLimit(image string, algo *pb.Algorithm) (string, error) {
	if sentence := algorithmFieldLimit(image, algo); sentence != "" {
		return sentence, nil
	}
	encoded, err := repository.AlgorithmJSON(algo)
	if err != nil {
		return "", err
	}
	if len(encoded) <= algorithmMaxBytes {
		return "", nil
	}
	return usercopy.AlgorithmTooLarge(image, encodedKilobytes(len(encoded))), nil
}

// encodedKilobytes rounds size up to a whole KB. A stored algorithm of
// 262145 bytes is 257 KB, so the sentence never calls an over-limit
// algorithm 256 KB.
func encodedKilobytes(size int) int {
	return (size + algorithmKilobyte - 1) / algorithmKilobyte
}

func algorithmFieldLimit(image string, algo *pb.Algorithm) string {
	functions := algo.GetFunctions()
	if len(functions) > algorithmMaxFunctions {
		return usercopy.AlgorithmTooManyFunctions(image, len(functions), algorithmMaxFunctions)
	}
	for _, function := range functions {
		if sentence := functionLimit(image, function); sentence != "" {
			return sentence
		}
	}
	namespaces := algo.GetNamespaces()
	if len(namespaces) > algorithmMaxNamespaces {
		return usercopy.AlgorithmTooManyNamespaces(image, len(namespaces), algorithmMaxNamespaces)
	}
	for _, namespace := range namespaces {
		n := utf8.RuneCountInString(namespace)
		if n > algorithmMaxNamespaceRunes {
			return usercopy.AlgorithmNamespaceTooLong(image, namespace, n, algorithmMaxNamespaceRunes)
		}
	}
	pathRunes := utf8.RuneCountInString(algo.GetFilePath())
	if pathRunes > algorithmMaxPathRunes {
		return usercopy.AlgorithmFilePathTooLong(image, pathRunes, algorithmMaxPathRunes)
	}
	return ""
}

func functionLimit(image string, function *pb.Algorithm_Function) string {
	name := function.GetName()
	nameRunes := utf8.RuneCountInString(name)
	if nameRunes > algorithmMaxNameRunes {
		return usercopy.AlgorithmFunctionNameTooLong(image, name, nameRunes, algorithmMaxNameRunes)
	}
	parameters := function.GetParameters()
	if len(parameters) > algorithmMaxParameters {
		return usercopy.AlgorithmTooManyParameters(image, name, len(parameters), algorithmMaxParameters)
	}
	for _, parameter := range parameters {
		if sentence := parameterLimit(image, name, parameter); sentence != "" {
			return sentence
		}
	}
	return ""
}

func parameterLimit(image, function string, parameter *pb.Algorithm_FunctionParameter) string {
	key := parameter.GetKey()
	keyRunes := utf8.RuneCountInString(key)
	if keyRunes > algorithmMaxKeyRunes {
		return usercopy.AlgorithmParameterKeyTooLong(image, function, key, keyRunes, algorithmMaxKeyRunes)
	}
	valueType := parameter.GetValueType()
	typeRunes := utf8.RuneCountInString(valueType)
	if typeRunes > algorithmMaxTypeRunes {
		return usercopy.AlgorithmParameterTypeTooLong(image, function, key, typeRunes, algorithmMaxTypeRunes)
	}
	// A missing default reads as an empty string. Both are under the cap.
	defRunes := utf8.RuneCountInString(parameter.GetDefaultValue())
	if defRunes > algorithmMaxDefaultRunes {
		return usercopy.AlgorithmDefaultTooLong(image, function, key, defRunes, algorithmMaxDefaultRunes)
	}
	return ""
}
