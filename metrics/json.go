package metrics

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
)

// WriteJSON writes the table as indented JSON with everything the reports
// hold, the rows in their order.
//
// JSON has no NaN and no infinity: every value that is not finite is written
// as null. ReadJSON reads null as NaN, so +Inf and −Inf come back as NaN;
// Table.Equal compares accordingly. Finite values come back exactly.
func (t *Table) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)

	err := enc.Encode(Table{Rows: t.rows()})
	if err != nil {
		return fmt.Errorf("metrics: write table: %w", err)
	}

	return nil
}

// ReadJSON reads a table written by WriteJSON. A value that was not finite
// when written is NaN in the table returned.
func ReadJSON(r io.Reader) (*Table, error) {
	var t Table

	err := json.NewDecoder(r).Decode(&t)
	if err != nil {
		return nil, fmt.Errorf("metrics: read table: %w", err)
	}

	return &t, nil
}

// jsonFloat is a float64 that is null in JSON when it is not finite, and NaN
// when it is read from null.
type jsonFloat float64

func (f jsonFloat) MarshalJSON() ([]byte, error) {
	v := float64(f)
	if !finite(v) {
		return []byte("null"), nil
	}

	return strconv.AppendFloat(nil, v, 'g', -1, 64), nil
}

func (f *jsonFloat) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*f = jsonFloat(math.NaN())

		return nil
	}

	v, err := strconv.ParseFloat(string(data), 64)
	if err != nil {
		return fmt.Errorf("metrics: %q is not a number", data)
	}

	*f = jsonFloat(v)

	return nil
}

type pairJSON struct {
	True     jsonFloat `json:"true"`
	Estimate jsonFloat `json:"estimate"`
	Error    jsonFloat `json:"error"`
}

// MarshalJSON writes the pair with null for every value that is not finite.
func (p Pair) MarshalJSON() ([]byte, error) {
	return json.Marshal(pairJSON{True: jsonFloat(p.True), Estimate: jsonFloat(p.Estimate), Error: jsonFloat(p.Error)})
}

// UnmarshalJSON reads a pair written by MarshalJSON, null as NaN.
func (p *Pair) UnmarshalJSON(data []byte) error {
	var v pairJSON

	err := json.Unmarshal(data, &v)
	if err != nil {
		return err
	}

	*p = Pair{True: float64(v.True), Estimate: float64(v.Estimate), Error: float64(v.Error)}

	return nil
}

type bandJSON struct {
	CenterFreq       float64     `json:"center_hz"`
	T60              Pair        `json:"t60"`
	T60TrueFrom      DecaySource `json:"t60_true_from"`
	T60EstimateFrom  DecaySource `json:"t60_estimate_from"`
	EDT              Pair        `json:"edt"`
	FilterT60        jsonFloat   `json:"filter_t60_s"`
	T60FilterLimited Marks       `json:"t60_filter_limited"`
	EDTFilterLimited Marks       `json:"edt_filter_limited"`
}

// MarshalJSON writes the band with null for every value that is not finite.
func (b BandReport) MarshalJSON() ([]byte, error) {
	return json.Marshal(bandJSON{
		CenterFreq:       b.CenterFreq,
		T60:              b.T60,
		T60TrueFrom:      b.T60TrueFrom,
		T60EstimateFrom:  b.T60EstimateFrom,
		EDT:              b.EDT,
		FilterT60:        jsonFloat(b.FilterT60),
		T60FilterLimited: b.T60FilterLimited,
		EDTFilterLimited: b.EDTFilterLimited,
	})
}

// UnmarshalJSON reads a band written by MarshalJSON, null as NaN.
func (b *BandReport) UnmarshalJSON(data []byte) error {
	var v bandJSON

	err := json.Unmarshal(data, &v)
	if err != nil {
		return err
	}

	*b = BandReport{
		CenterFreq:       v.CenterFreq,
		T60:              v.T60,
		T60TrueFrom:      v.T60TrueFrom,
		T60EstimateFrom:  v.T60EstimateFrom,
		EDT:              v.EDT,
		FilterT60:        float64(v.FilterT60),
		T60FilterLimited: v.T60FilterLimited,
		EDTFilterLimited: v.EDTFilterLimited,
	}

	return nil
}

type channelJSON struct {
	PreDelayError   int          `json:"pre_delay_error_samples"`
	PreDelayErrorMs jsonFloat    `json:"pre_delay_error_ms"`
	Bands           []BandReport `json:"bands"`
	DRR             Pair         `json:"drr_db"`
	C50             Pair         `json:"c50_db"`
	C80             Pair         `json:"c80_db"`
	EDCDistance     jsonFloat    `json:"edc_distance_db"`
	NPM             jsonFloat    `json:"npm_db"`
	LSDEarly        jsonFloat    `json:"lsd_early_db"`
	LSDLate         jsonFloat    `json:"lsd_late_db"`
	LSDEarlySmooth  jsonFloat    `json:"lsd_early_smoothed_db"`
	LSDLateSmooth   jsonFloat    `json:"lsd_late_smoothed_db"`
	Resynthesis     jsonFloat    `json:"resynthesis_db"`
	NPMBand         jsonFloat    `json:"npm_band_db"`
	DRRBand         Pair         `json:"drr_band_db"`
	LSDEarlyBand    jsonFloat    `json:"lsd_early_band_db"`
	LSDLateBand     jsonFloat    `json:"lsd_late_band_db"`
	LSDEarlySmBand  jsonFloat    `json:"lsd_early_smoothed_band_db"`
	LSDLateSmBand   jsonFloat    `json:"lsd_late_smoothed_band_db"`
}

// MarshalJSON writes the report with null for every value that is not
// finite.
func (c ChannelReport) MarshalJSON() ([]byte, error) {
	return json.Marshal(channelJSON{
		PreDelayError:   c.PreDelayError,
		PreDelayErrorMs: jsonFloat(c.PreDelayErrorMs),
		Bands:           c.Bands,
		DRR:             c.DRR,
		C50:             c.C50,
		C80:             c.C80,
		EDCDistance:     jsonFloat(c.EDCDistance),
		NPM:             jsonFloat(c.NPM),
		LSDEarly:        jsonFloat(c.LSDEarly),
		LSDLate:         jsonFloat(c.LSDLate),
		LSDEarlySmooth:  jsonFloat(c.LSDEarlySmoothed),
		LSDLateSmooth:   jsonFloat(c.LSDLateSmoothed),
		Resynthesis:     jsonFloat(c.Resynthesis),
		NPMBand:         jsonFloat(c.NPMBand),
		DRRBand:         c.DRRBand,
		LSDEarlyBand:    jsonFloat(c.LSDEarlyBand),
		LSDLateBand:     jsonFloat(c.LSDLateBand),
		LSDEarlySmBand:  jsonFloat(c.LSDEarlySmoothedBand),
		LSDLateSmBand:   jsonFloat(c.LSDLateSmoothedBand),
	})
}

// UnmarshalJSON reads a report written by MarshalJSON, null as NaN.
func (c *ChannelReport) UnmarshalJSON(data []byte) error {
	var v channelJSON

	err := json.Unmarshal(data, &v)
	if err != nil {
		return err
	}

	*c = ChannelReport{
		PreDelayError:    v.PreDelayError,
		PreDelayErrorMs:  float64(v.PreDelayErrorMs),
		Bands:            v.Bands,
		DRR:              v.DRR,
		C50:              v.C50,
		C80:              v.C80,
		EDCDistance:      float64(v.EDCDistance),
		NPM:              float64(v.NPM),
		LSDEarly:         float64(v.LSDEarly),
		LSDLate:          float64(v.LSDLate),
		LSDEarlySmoothed: float64(v.LSDEarlySmooth),
		LSDLateSmoothed:  float64(v.LSDLateSmooth),
		Resynthesis:      float64(v.Resynthesis),

		NPMBand:              float64(v.NPMBand),
		DRRBand:              v.DRRBand,
		LSDEarlyBand:         float64(v.LSDEarlyBand),
		LSDLateBand:          float64(v.LSDLateBand),
		LSDEarlySmoothedBand: float64(v.LSDEarlySmBand),
		LSDLateSmoothedBand:  float64(v.LSDLateSmBand),
	}

	return nil
}

type reportJSON struct {
	SampleRate int             `json:"sample_rate"`
	SISDR      jsonFloat       `json:"si_sdr_db"`
	Band       Band            `json:"band"`
	Channels   []ChannelReport `json:"channels"`
}

// MarshalJSON writes the report with null for every value that is not
// finite.
func (r Report) MarshalJSON() ([]byte, error) {
	return json.Marshal(reportJSON{SampleRate: r.SampleRate, SISDR: jsonFloat(r.SISDR), Band: r.Band, Channels: r.Channels})
}

// UnmarshalJSON reads a report written by MarshalJSON, null as NaN.
func (r *Report) UnmarshalJSON(data []byte) error {
	var v reportJSON

	err := json.Unmarshal(data, &v)
	if err != nil {
		return err
	}

	*r = Report{SampleRate: v.SampleRate, SISDR: float64(v.SISDR), Band: v.Band, Channels: v.Channels}

	return nil
}
