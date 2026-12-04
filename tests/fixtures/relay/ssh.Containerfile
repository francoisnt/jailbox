ARG BASE_IMAGE_DEBIAN
FROM ${BASE_IMAGE_DEBIAN}
RUN apt-get update && apt-get install -y --no-install-recommends git openssh-server \
    && rm -rf /var/lib/apt/lists/* /etc/ssh/ssh_host_* \
    && useradd -m -s /usr/bin/git-shell git && passwd -d git \
    && install -d -m 0755 /run/sshd /fixture \
    && install -d -m 0700 -o git -g git /srv/git \
    && runuser -u git -- git init --bare --initial-branch=main /srv/git/upstream.git \
    && chmod 0700 /srv/git/upstream.git
COPY sshd_config /etc/ssh/sshd_config
COPY pre-receive /srv/git/upstream.git/hooks/pre-receive
RUN chmod 0755 /srv/git/upstream.git/hooks/pre-receive
EXPOSE 2222
CMD ["/usr/sbin/sshd", "-D", "-e", "-f", "/etc/ssh/sshd_config"]
