import ClientCore
import SwiftUI

struct PortForwardingSheet: View {
    @Bindable var controller: AppController
    @State private var direction: PortForwardDirection = .local
    @State private var bindAddress = "127.0.0.1"
    @State private var listenPort = "8080"
    @State private var targetHost = "localhost"
    @State private var targetPort = "3000"
    @State private var errorMessage: String?
    @State private var isWorking = false

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Label("Port Forwarding", systemImage: "point.3.connected.trianglepath.dotted")
                    .font(.headline)
                Spacer()
                Button("Done") { controller.store.portForwardSheetOpen = false }
                    .keyboardShortcut(.cancelAction)
                    .accessibilityIdentifier("portal.portForward.done")
            }

            Form {
                Picker("Direction", selection: $direction) {
                    Text("Local (-L)").tag(PortForwardDirection.local)
                    Text("Remote (-R)").tag(PortForwardDirection.remote)
                }
                .pickerStyle(.segmented)
                .accessibilityIdentifier("portal.portForward.direction")

                HStack {
                    TextField("Bind Address", text: $bindAddress)
                        .accessibilityIdentifier("portal.portForward.bindAddress")
                    TextField("Listen Port", text: $listenPort)
                        .frame(width: 90)
                        .accessibilityIdentifier("portal.portForward.listenPort")
                }
                HStack {
                    TextField("Target Host", text: $targetHost)
                        .accessibilityIdentifier("portal.portForward.targetHost")
                    TextField("Target Port", text: $targetPort)
                        .frame(width: 90)
                        .accessibilityIdentifier("portal.portForward.targetPort")
                }

                if let errorMessage {
                    Text(errorMessage).font(.caption).foregroundStyle(.red)
                }

                Button(isWorking ? "Adding…" : "Add Forward") {
                    guard let lp = Int(listenPort), let tp = Int(targetPort) else {
                        errorMessage = "Ports must be valid integers."
                        return
                    }
                    let rule = PortForwardRule(
                        hostID: controller.store.activeHostID ?? "local",
                        direction: direction,
                        bindAddress: bindAddress,
                        listenPort: lp,
                        targetHost: targetHost,
                        targetPort: tp
                    )
                    isWorking = true
                    Task {
                        do {
                            try await controller.addPortForward(rule)
                            errorMessage = nil
                        } catch {
                            errorMessage = error.localizedDescription
                        }
                        isWorking = false
                    }
                }
                .disabled(isWorking)
                .buttonStyle(.borderedProminent)
                .accessibilityIdentifier("portal.portForward.add")
            }

            Divider()

            Text("Active Forwards (\(controller.store.portForwards.rules.count))")
                .font(.subheadline.weight(.semibold))

            if controller.store.portForwards.rules.isEmpty {
                Text("No active port forwards.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .padding(.vertical, 8)
            } else {
                List {
                    ForEach(controller.store.portForwards.rules) { rule in
                        HStack {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(rule.summary)
                                    .font(.system(.body, design: .monospaced))
                                Text("\(rule.hostID) · \(rule.direction.flavor)")
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                            }
                            Spacer()
                            if let url = rule.openBrowserURL {
                                Button("Open") { NSWorkspace.shared.open(url) }
                                    .buttonStyle(.borderless)
                            }
                            Button(role: .destructive) {
                                Task {
                                    do {
                                        try await controller.removePortForward(id: rule.id)
                                        errorMessage = nil
                                    } catch {
                                        errorMessage = error.localizedDescription
                                    }
                                }
                            } label: {
                                Image(systemName: "trash")
                            }
                            .buttonStyle(.borderless)
                        }
                    }
                }
                .frame(height: 160)
            }
        }
        .padding(20)
        .frame(width: 500)
    }
}
