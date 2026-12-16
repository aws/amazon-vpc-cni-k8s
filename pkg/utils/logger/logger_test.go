// Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may
// not use this file except in compliance with the License. A copy of the
// License is located at
//
//     http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
// express or implied. See the License for the specific language governing
// permissions and limitations under the License.

package logger

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

func TestEnvLogFilePath(t *testing.T) {
	path := "/var/log/test.log"
	_ = os.Setenv(envLogFilePath, path)
	defer os.Unsetenv(envLogFilePath)

	assert.Equal(t, path, GetLogLocation())
}

func TestLoggerGetSameInstance(t *testing.T) {
	log1 := Get()
	log2 := Get()

	assert.True(t, log1 == log2)
}

func TestLoggerNewReturnsIndependentLogger(t *testing.T) {
	logConfig := LoadLogConfig()
	// New() creates an independent logger for the caller; it must not replace
	// the singleton returned by Get().
	log1 := New(logConfig)
	log2 := Get()

	assert.NotNil(t, log1)
	assert.NotNil(t, log2)
	assert.False(t, log1 == log2, "New() must not replace the Get() singleton")
}

func TestGetConcurrentSafety(t *testing.T) {
	const goroutines = 20
	instances := make([]Logger, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			instances[idx] = Get()
		}(i)
	}
	wg.Wait()
	for i := 1; i < goroutines; i++ {
		assert.True(t, instances[0] == instances[i], "Get() must always return the same singleton")
	}
}

func TestGetLogFileLocationReturnsDefaultPath(t *testing.T) {
	defaultPath := "/host/var/log/aws-routed-eni/ipamd.log"
	assert.Equal(t, defaultPath, GetLogLocation())
}

func TestLogLevelReturnsOverriddenLevel(t *testing.T) {
	_ = os.Setenv(envLogLevel, "INFO")
	defer os.Unsetenv(envLogLevel)

	expectedLogLevel := zapcore.InfoLevel
	inputLogLevel := GetLogLevel()
	assert.Equal(t, expectedLogLevel, getZapLevel(inputLogLevel))
}

func TestLogLevelReturnsDefaultLevelWhenEnvNotSet(t *testing.T) {
	expectedLogLevel := zapcore.DebugLevel
	inputLogLevel := GetLogLevel()
	assert.Equal(t, expectedLogLevel, getZapLevel(inputLogLevel))
}

func TestLogLevelReturnsDefaultLevelWhenEnvSetToInvalidValue(t *testing.T) {
	_ = os.Setenv(envLogLevel, "EVERYTHING")
	defer os.Unsetenv(envLogLevel)

	var expectedLogLevel zapcore.Level
	inputLogLevel := GetLogLevel()
	expectedLogLevel = zapcore.DebugLevel
	assert.Equal(t, expectedLogLevel, getZapLevel(inputLogLevel))
}

func TestGetPluginLogFilePathEmpty(t *testing.T) {
	expectedWriter := zapcore.Lock(os.Stderr)
	inputPluginLogFile := ""
	assert.Equal(t, expectedWriter, getPluginLogFilePath(inputPluginLogFile))
}

func TestGetPluginLogFilePathStdout(t *testing.T) {
	expectedWriter := zapcore.Lock(os.Stdout)
	inputPluginLogFile := "stdout"
	assert.Equal(t, expectedWriter, getPluginLogFilePath(inputPluginLogFile))
}

func TestGetPluginLogFilePath(t *testing.T) {
	inputPluginLogFile := "/var/log/aws-routed-eni/plugin.log"
	expectedLumberJackLogger := &lumberjack.Logger{
		Filename:   "/var/log/aws-routed-eni/plugin.log",
		MaxSize:    100,
		MaxBackups: 5,
		MaxAge:     30,
		Compress:   true,
	}
	assert.Equal(t, zapcore.AddSync(expectedLumberJackLogger), getPluginLogFilePath(inputPluginLogFile))
}

// Constructing a logger must not touch the log destination. This test points a
// logger at a not-yet-existing file and asserts the file is NOT created merely
// by building the logger. The first write must only happen when something is
// actually logged.
func TestNewDoesNotWriteAtConstruction(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "nested", "ipamd.log")

	logConfig := &Configuration{
		LogLevel:    "Debug",
		LogLocation: logFile,
	}
	_ = New(logConfig)

	_, err := os.Stat(logFile)
	assert.True(t, os.IsNotExist(err),
		"building a logger must not create or write to the log file %q, but it exists after New()", logFile)
}

// Lazy() returns a logger proxy that must not build or configure the underlying
// logger until one of its methods is actually called (avoids touching disk at
// package-init time), deferring to whatever logger main() installs via New().
func TestLazyDoesNotBuildUntilUsed(t *testing.T) {
	// Reset package state so this test is independent of ordering.
	logInstance = nil
	logOnce = sync.Once{}

	_ = Lazy()

	assert.Nil(t, logInstance, "Lazy() must not construct the underlying logger before any log method is called")
}
