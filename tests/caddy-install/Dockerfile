# A small server with systemd and SSH, as coco-deploy expects it.
ARG SYSTEM
FROM ${SYSTEM}
RUN apt-get -q update \
	&& DEBIAN_FRONTEND=noninteractive apt-get -q install -y --no-install-recommends \
		systemd systemd-sysv dbus openssh-server iproute2 python3 \
	&& rm -f /usr/sbin/policy-rc.d \
	&& mkdir -p -m 700 /root/.ssh
# Without policy-rc.d, packages start their services, like on a real server.
COPY key.pub /root/.ssh/authorized_keys
CMD ["/sbin/init"]
