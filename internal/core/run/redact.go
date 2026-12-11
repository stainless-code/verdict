package run

import "github.com/stainless-code/verdict/internal/argvshape"

const (
	promptPlaceholder = argvshape.PromptPlaceholder
	redactedValue     = argvshape.RedactedValue
)

func recordArgv(argv []string, prompt string, environ []string) (shape, secrets []string) {
	return argvshape.Record(argv, prompt, environ)
}

func secretValues(environ []string) []string {
	return argvshape.SecretValues(environ)
}

func isSecretValue(arg string, secrets []string) bool {
	return argvshape.IsSecretValue(arg, secrets)
}
