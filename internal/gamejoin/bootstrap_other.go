//go:build !windows

package gamejoin

// PredeployBridgeDLL is a no-op on non-Windows platforms.
func (c *Client) PredeployBridgeDLL() {}

func (c *Client) defaultEnsureLiveBridge() bool {
	return false
}
