import ClientCore
import SwiftUI
import Sync

struct AudioControlsView: View {
    let controller: AppController

    var body: some View {
        @Bindable var store = controller.store
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Label("Portal Audio", systemImage: "waveform")
                    .font(.headline)
                Spacer()
                Text("com.superlogical.audio")
                    .font(.system(.caption2, design: .monospaced))
                    .foregroundStyle(.secondary)
            }

            Toggle("Microphone Stream", isOn: $store.audioStatus.microphoneEnabled)
                .accessibilityIdentifier("portal.audio.micToggle")
            Toggle("Speaker Stream", isOn: $store.audioStatus.speakerEnabled)
                .accessibilityIdentifier("portal.audio.speakerToggle")

            Picker("PCM Subprotocol", selection: $store.audioStatus.activeSubprotocol) {
                ForEach(AudioSubprotocol.allCases, id: \.self) { proto in
                    Text(proto.displayName).tag(proto)
                }
            }
            .accessibilityIdentifier("portal.audio.subprotocol")

            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Text("Input Level").font(.caption)
                    ProgressView(value: controller.store.audioStatus.inputLevel)
                    Button {
                        controller.store.audioStatus.microphoneMuted.toggle()
                    } label: {
                        Image(systemName: controller.store.audioStatus.microphoneMuted ? "mic.slash.fill" : "mic.fill")
                    }
                    .buttonStyle(.borderless)
                    .accessibilityIdentifier("portal.audio.micMute")
                    .accessibilityLabel("Toggle microphone mute")
                }
                HStack {
                    Text("Output Level").font(.caption)
                    ProgressView(value: controller.store.audioStatus.outputLevel)
                    Button {
                        controller.store.audioStatus.speakerMuted.toggle()
                    } label: {
                        Image(systemName: controller.store.audioStatus.speakerMuted ? "speaker.slash.fill" : "speaker.wave.2.fill")
                    }
                    .buttonStyle(.borderless)
                    .accessibilityIdentifier("portal.audio.speakerMute")
                    .accessibilityLabel("Toggle speaker mute")
                }
            }

            HStack {
                Circle()
                    .fill(controller.store.audioStatus.driverInstalled ? Color.green : Color.orange)
                    .frame(width: 7, height: 7)
                Text(controller.store.audioStatus.driverInstalled ? "Virtual audio driver ready" : "Using software PCM fallback")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
        }
        .padding(16)
        .frame(width: 340)
    }
}
