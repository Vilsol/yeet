package serve

import (
	"testing"

	"github.com/spf13/viper"
)

func TestRedisLoginFlags(t *testing.T) {
	for flag, key := range map[string]string{"user": "username", "pass": "password"} {
		if err := s3RedisCmd.Flags().Set(flag, "from-flag"); err != nil {
			t.Fatal(err)
		}
		if got := viper.GetString(key); got != "from-flag" {
			t.Errorf("--%s: %s is %q", flag, key, got)
		}
	}
}
