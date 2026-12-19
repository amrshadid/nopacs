import datetime

from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class StudyLinkState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STUDY_LINK_STATE_UNSPECIFIED: _ClassVar[StudyLinkState]
    STUDY_LINK_STATE_OPEN: _ClassVar[StudyLinkState]
    STUDY_LINK_STATE_REVOKED: _ClassVar[StudyLinkState]
    STUDY_LINK_STATE_EXPIRED: _ClassVar[StudyLinkState]
STUDY_LINK_STATE_UNSPECIFIED: StudyLinkState
STUDY_LINK_STATE_OPEN: StudyLinkState
STUDY_LINK_STATE_REVOKED: StudyLinkState
STUDY_LINK_STATE_EXPIRED: StudyLinkState

class CreateStudyLinkRequest(_message.Message):
    __slots__ = ("tenant", "study", "study_uid", "lifetime", "description")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    STUDY_FIELD_NUMBER: _ClassVar[int]
    STUDY_UID_FIELD_NUMBER: _ClassVar[int]
    LIFETIME_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    study: str
    study_uid: str
    lifetime: _duration_pb2.Duration
    description: str
    def __init__(self, tenant: _Optional[str] = ..., study: _Optional[str] = ..., study_uid: _Optional[str] = ..., lifetime: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., description: _Optional[str] = ...) -> None: ...

class StudyLink(_message.Message):
    __slots__ = ("id", "state", "study", "study_uid", "study_id", "create_time", "expire_time", "revoke_time", "description", "key_id", "masked")
    ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    STUDY_FIELD_NUMBER: _ClassVar[int]
    STUDY_UID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    REVOKE_TIME_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    id: str
    state: StudyLinkState
    study: str
    study_uid: str
    study_id: str
    create_time: _timestamp_pb2.Timestamp
    expire_time: _timestamp_pb2.Timestamp
    revoke_time: _timestamp_pb2.Timestamp
    description: str
    key_id: str
    masked: bool
    def __init__(self, id: _Optional[str] = ..., state: _Optional[_Union[StudyLinkState, str]] = ..., study: _Optional[str] = ..., study_uid: _Optional[str] = ..., study_id: _Optional[str] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., revoke_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., description: _Optional[str] = ..., key_id: _Optional[str] = ..., masked: _Optional[bool] = ...) -> None: ...

class CreateStudyLinkResponse(_message.Message):
    __slots__ = ("link", "token", "link_path", "tenant_path")
    LINK_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    LINK_PATH_FIELD_NUMBER: _ClassVar[int]
    TENANT_PATH_FIELD_NUMBER: _ClassVar[int]
    link: StudyLink
    token: str
    link_path: str
    tenant_path: str
    def __init__(self, link: _Optional[_Union[StudyLink, _Mapping]] = ..., token: _Optional[str] = ..., link_path: _Optional[str] = ..., tenant_path: _Optional[str] = ...) -> None: ...

class GetStudyLinkRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetStudyLinkResponse(_message.Message):
    __slots__ = ("link",)
    LINK_FIELD_NUMBER: _ClassVar[int]
    link: StudyLink
    def __init__(self, link: _Optional[_Union[StudyLink, _Mapping]] = ...) -> None: ...

class ListStudyLinksRequest(_message.Message):
    __slots__ = ("tenant", "key_id", "study", "include_ended", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    KEY_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_ENDED_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    key_id: str
    study: str
    include_ended: bool
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., key_id: _Optional[str] = ..., study: _Optional[str] = ..., include_ended: _Optional[bool] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListStudyLinksResponse(_message.Message):
    __slots__ = ("links", "next_page_token")
    LINKS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    links: _containers.RepeatedCompositeFieldContainer[StudyLink]
    next_page_token: str
    def __init__(self, links: _Optional[_Iterable[_Union[StudyLink, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class RevokeStudyLinkRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class RevokeStudyLinkResponse(_message.Message):
    __slots__ = ("link",)
    LINK_FIELD_NUMBER: _ClassVar[int]
    link: StudyLink
    def __init__(self, link: _Optional[_Union[StudyLink, _Mapping]] = ...) -> None: ...

class StudyLinkChanged(_message.Message):
    __slots__ = ("link_id",)
    LINK_ID_FIELD_NUMBER: _ClassVar[int]
    link_id: str
    def __init__(self, link_id: _Optional[str] = ...) -> None: ...
