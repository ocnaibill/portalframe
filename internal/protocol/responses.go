package protocol

import (
	"encoding/json"
	"io"
)

type statusVersion struct {
	Name     string `json:"name"`
	Protocol int32  `json:"protocol"`
}

type statusPlayers struct {
	Max    int `json:"max"`
	Online int `json:"online"`
}

type textComponent struct {
	Text string `json:"text"`
}

type statusResponse struct {
	Version     statusVersion `json:"version"`
	Players     statusPlayers `json:"players"`
	Description textComponent `json:"description"`
}

// WriteStatusResponse responde ao Status Request com um MOTD gerado pelo proxy.
// protocol é ecoado do cliente para ele não mostrar "versão incompatível".
// O MOTD aceita os códigos de cor com § (ex.: "§cOffline").
func WriteStatusResponse(w io.Writer, versionName string, protocol int32, motd string) error {
	body, err := json.Marshal(statusResponse{
		Version:     statusVersion{Name: versionName, Protocol: protocol},
		Description: textComponent{Text: motd},
	})
	if err != nil {
		return err
	}
	return WritePacket(w, 0x00, AppendString(nil, string(body)))
}

// WritePong responde ao Ping Request (0x01) com o mesmo payload.
func WritePong(w io.Writer, payload []byte) error {
	return WritePacket(w, 0x01, payload)
}

// WriteLoginDisconnect expulsa o jogador durante o login com uma mensagem.
func WriteLoginDisconnect(w io.Writer, message string) error {
	body, err := json.Marshal(textComponent{Text: message})
	if err != nil {
		return err
	}
	return WritePacket(w, 0x00, AppendString(nil, string(body)))
}
