package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func gaugeValue(t *testing.T, metric prometheus.Metric) float64 {
	t.Helper()
	value := &dto.Metric{}
	if err := metric.Write(value); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	return value.GetGauge().GetValue()
}

func seriesCount(collector prometheus.Collector) int {
	metricsCh := make(chan prometheus.Metric)
	go func() {
		collector.Collect(metricsCh)
		close(metricsCh)
	}()
	count := 0
	for range metricsCh {
		count++
	}
	return count
}

func TestCalibrationMetricsKeepBaseUnits(t *testing.T) {
	ResetTaskPricingCalibrationMetrics()
	SetTaskPricingCalibration("sd", "sd-model", "auto", "files-a", "hash-a", 24, 30, 0.00004, 0, 0, [6]float64{})
	SetTaskPricingCalibration("video", "video-model", "bfloat16", "files-v", "hash-v", 24, 0, 0, 45, 0.000001, [6]float64{})
	SetTaskPricingCalibration("llm", "llm-model", "bfloat16", "files-b", "hash-b", 24, 0, 0, 0, 0, [6]float64{12, 0.002, 0.3, 120, 10, 5})
	SetGPUExecutionCalibration("llm", "A100", 40, "llm-model", "bfloat16", "files-b", "hash-b", 16, 24, 15, 0.00003, 40, 0.000002, [6]float64{10, 0.001, 0.2, 100, 8, 4}, 9)

	assertGauge := func(name string, got, want float64) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: expected %g, got %g", name, want, got)
		}
	}
	assertGauge("aggregate sd overhead", gaugeValue(t, TaskPricingSDOverheadSeconds.WithLabelValues("sd-model", "auto", "files-a", "hash-a", "24")), 30)
	assertGauge("aggregate sd", gaugeValue(t, TaskPricingSecondsPerSDPixelStep.WithLabelValues("sd-model", "auto", "files-a", "hash-a", "24")), 0.00004)
	assertGauge("aggregate video overhead", gaugeValue(t, TaskPricingVideoOverheadSeconds.WithLabelValues("video-model", "bfloat16", "files-v", "hash-v", "24")), 45)
	assertGauge("aggregate video rate", gaugeValue(t, TaskPricingSecondsPerVideoUnit.WithLabelValues("video-model", "bfloat16", "files-v", "hash-v", "24")), 0.000001)
	assertGauge("aggregate llm input", gaugeValue(t, TaskPricingLLMCoefficient.WithLabelValues("text_input", "llm-model", "bfloat16", "files-b", "hash-b", "24")), 0.002)
	assertGauge("aggregate llm image", gaugeValue(t, TaskPricingLLMCoefficient.WithLabelValues("image_count", "llm-model", "bfloat16", "files-b", "hash-b", "24")), 10)
	labels := []string{"llm", "A100", "40", "llm-model", "bfloat16", "files-b", "hash-b", "16", "24"}
	assertGauge("gpu sd overhead", gaugeValue(t, GPUExecutionSDOverheadSeconds.WithLabelValues(labels...)), 15)
	assertGauge("gpu sd", gaugeValue(t, GPUExecutionSecondsPerSDPixelStep.WithLabelValues(labels...)), 0.00003)
	assertGauge("gpu llm output", gaugeValue(t, GPUExecutionLLMCoefficient.WithLabelValues(append([]string{"output"}, labels...)...)), 0.2)
	assertGauge("gpu llm samples", gaugeValue(t, GPUExecutionCalibrationSamples.WithLabelValues(labels...)), 9)
}

func TestCalibrationMetricsSeparateModelFileSets(t *testing.T) {
	ResetTaskPricingCalibrationMetrics()
	SetTaskPricingCalibration("sd", "sd-model", "bfloat16", "files-a", "hash-q", 24, 30, 0.1, 0, 0, [6]float64{})
	SetTaskPricingCalibration("sd", "sd-model", "bfloat16", "files-b", "hash-q", 24, 40, 0.2, 0, 0, [6]float64{})
	SetGPUExecutionCalibration("sd", "A100", 40, "sd-model", "bfloat16", "files-a", "hash-q", 24, 24, 15, 0.3, 0, 0, [6]float64{}, 10)
	SetGPUExecutionCalibration("sd", "A100", 40, "sd-model", "bfloat16", "files-b", "hash-q", 24, 24, 25, 0.4, 0, 0, [6]float64{}, 11)

	if got := gaugeValue(t, TaskPricingSecondsPerSDPixelStep.WithLabelValues("sd-model", "bfloat16", "files-a", "hash-q", "24")); got != 0.1 {
		t.Fatalf("expected files-a aggregate rate 0.1, got %g", got)
	}
	if got := gaugeValue(t, TaskPricingSecondsPerSDPixelStep.WithLabelValues("sd-model", "bfloat16", "files-b", "hash-q", "24")); got != 0.2 {
		t.Fatalf("expected files-b aggregate rate 0.2, got %g", got)
	}
	if got := gaugeValue(t, GPUExecutionCalibrationSamples.WithLabelValues("sd", "A100", "40", "sd-model", "bfloat16", "files-a", "hash-q", "24", "24")); got != 10 {
		t.Fatalf("expected files-a samples 10, got %g", got)
	}
	if got := gaugeValue(t, GPUExecutionCalibrationSamples.WithLabelValues("sd", "A100", "40", "sd-model", "bfloat16", "files-b", "hash-q", "24", "24")); got != 11 {
		t.Fatalf("expected files-b samples 11, got %g", got)
	}
}

func TestDeleteGPUExecutionCalibrationRemovesOnlyMatchingSeries(t *testing.T) {
	ResetTaskPricingCalibrationMetrics()
	SetGPUExecutionCalibration("sd", "A100", 40, "sd-model", "bfloat16", "files-a", "hash-q", 8, 24, 15, 0.3, 0, 0, [6]float64{1, 2, 3, 4, 5, 6}, 10)
	SetGPUExecutionCalibration("sd", "A100", 40, "sd-model", "bfloat16", "files-a", "hash-q", 8, 16, 15, 0.3, 0, 0, [6]float64{1, 2, 3, 4, 5, 6}, 10)

	DeleteGPUExecutionCalibration("sd", "A100", 40, "sd-model", "bfloat16", "files-a", "hash-q", 8, 24)

	checks := []struct {
		name      string
		collector prometheus.Collector
		want      int
	}{
		{"sd overhead", GPUExecutionSDOverheadSeconds, 1},
		{"sd rate", GPUExecutionSecondsPerSDPixelStep, 1},
		{"video overhead", GPUExecutionVideoOverheadSeconds, 1},
		{"video rate", GPUExecutionSecondsPerVideoUnit, 1},
		{"llm coefficient", GPUExecutionLLMCoefficient, 6},
		{"samples", GPUExecutionCalibrationSamples, 1},
	}
	for _, check := range checks {
		if got := seriesCount(check.collector); got != check.want {
			t.Fatalf("%s series count = %d, want %d", check.name, got, check.want)
		}
	}
	if got := gaugeValue(t, GPUExecutionCalibrationSamples.WithLabelValues("sd", "A100", "40", "sd-model", "bfloat16", "files-a", "hash-q", "8", "16")); got != 10 {
		t.Fatalf("expected remaining series samples 10, got %g", got)
	}
}
