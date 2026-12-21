Name:           portal
Version:        0.1.0_preview.1
Release:        1%{?dist}
Summary:        Open window server for terminals (rex 1.1.0-preview.1 parity)
License:        MIT
URL:            https://github.com/rvabraham/portal
Source0:        portal-linux-%{_arch}.tar.gz

%description
Portal runs programs on PTYs with a libghostty-vt replica and streams raw
terminal output and binary data channels to native and CLI clients.

%install
mkdir -p %{buildroot}%{_bindir}
mkdir -p %{buildroot}%{_unitdir}
install -m 0755 portal %{buildroot}%{_bindir}/portal
install -m 0755 portaldev %{buildroot}%{_bindir}/portaldev
install -m 0755 portal-net-tailscale %{buildroot}%{_bindir}/portal-net-tailscale
install -m 0755 portal-net-pair %{buildroot}%{_bindir}/portal-net-pair
ln -s portal %{buildroot}%{_bindir}/portal-open
install -m 0644 portal.service %{buildroot}%{_unitdir}/portal.service
install -m 0644 portal.socket %{buildroot}%{_unitdir}/portal.socket

%files
%license LICENSE
%{_bindir}/portal
%{_bindir}/portal-open
%{_bindir}/portaldev
%{_bindir}/portal-net-tailscale
%{_bindir}/portal-net-pair
%{_unitdir}/portal.service
%{_unitdir}/portal.socket

%changelog
* Mon Dec 21 2026 Portal Maintainers <maintainers@portal.dev> - 0.1.0_preview.1-1
- Initial Milestone 7 unified release packaging.
