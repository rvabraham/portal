package protocol

// DataStreamHeader identifies a multiplexed data stream carried on the pipe pair.
type DataStreamHeader struct {
	StreamID    uint64 `json:"stream_id"`
	BlockID     string `json:"block_id"`
	DataRefID   string `json:"data_ref_id"`
	Subprotocol string `json:"subprotocol"`
}

// DataOpen opens a bidirectional data stream.
type DataOpen struct {
	Header DataStreamHeader `json:"header"`
}

// DataInputEnd signals EOF on the sender-to-receiver direction of a stream.
type DataInputEnd struct {
	StreamID uint64 `json:"stream_id"`
}

// DataOutputEnd signals EOF on the receiver-to-sender direction of a stream.
type DataOutputEnd struct {
	StreamID uint64 `json:"stream_id"`
}

// DataStopInput asks the peer to stop sending further stream bytes.
type DataStopInput struct {
	StreamID uint64 `json:"stream_id"`
}

// DataCause classifies why a data stream ended or was canceled.
type DataCause string

const (
	DataCauseOK       DataCause = "ok"
	DataCauseCanceled DataCause = "canceled"
	DataCauseError    DataCause = "error"
	DataCauseClosed   DataCause = "closed"
)

// DataCancel aborts a data stream with a cause.
type DataCancel struct {
	StreamID uint64    `json:"stream_id"`
	Cause    DataCause `json:"cause"`
	Message  string    `json:"message,omitempty"`
}

// DataClosed confirms that a data stream has been fully torn down.
type DataClosed struct {
	StreamID uint64    `json:"stream_id"`
	Cause    DataCause `json:"cause"`
	Message  string    `json:"message,omitempty"`
}
